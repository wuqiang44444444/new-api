package billingexpr

import (
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/relaykit/dto"

	"github.com/MoeForge/moego/ojson"
	"github.com/expr-lang/expr"
)

// RunExpr compiles (with cache) and executes an expression string.
// The environment exposes:
//   - p, c             — prompt / completion tokens (auto-excluding separately-priced sub-categories)
//   - len              — total input context length for tier conditions (never reduced by sub-category exclusion)
//   - cr, cc, cc1h, cc12h — cache read / creation / creation-1h / creation-12h tokens
//   - tier(name, value) — trace callback that records which tier matched
//   - max, min, abs, ceil, floor — standard math helpers
//
// Returns the resulting float64 quota (before group ratio) and a TraceResult
// with side-channel info captured by tier() during execution.
func RunExpr(exprStr string, params TokenParams) (float64, TraceResult, error) {
	return RunExprWithRequest(exprStr, params, RequestInput{})
}

func RunExprWithRequest(exprStr string, params TokenParams, request RequestInput) (float64, TraceResult, error) {
	return RunExprByHashWithRequest(exprStr, ExprHashString(exprStr), params, request)
}

// RunExprByHash is like RunExpr but accepts a pre-computed hash for the cache
// lookup, avoiding a redundant SHA-256 computation when the caller already
// holds BillingSnapshot.ExprHash.
func RunExprByHash(exprStr, hash string, params TokenParams) (float64, TraceResult, error) {
	return RunExprByHashWithRequest(exprStr, hash, params, RequestInput{})
}

func RunExprByHashWithRequest(exprStr, hash string, params TokenParams, request RequestInput) (float64, TraceResult, error) {
	if request.frozenRuleHash != "" && (request.frozenRuleHash != hash || hash != ExprHashString(exprStr)) {
		return 0, TraceResult{}, fmt.Errorf("frozen request rules belong to a different expression")
	}
	entry, err := compileEntryFromCacheByHash(exprStr, hash)
	if err != nil {
		if request.RecordCalculation {
			return 0, TraceResult{}, calculationError{cause: err, phase: "compile"}
		}
		return 0, TraceResult{}, err
	}
	return runProgram(entry, params, request)
}

func runProgram(entry *cachedEntry, params TokenParams, request RequestInput) (float64, TraceResult, error) {
	requestRules, usedVars := entry.requestRules, entry.usedVars
	usesExchangeRate := entry.usesExchangeRate
	if request.frozenRuleProgram != nil {
		usedVars = request.frozenRuleVars
		usesExchangeRate = usedVars[UsdExchangeRateFunc]
	}
	if usesExchangeRate {
		if err := request.ExchangeRate.Validate(); err != nil {
			return 0, TraceResult{}, err
		}
	}
	if usedVars["service_tier"] && !ValidServiceTier(request.ServiceTier) {
		return 0, TraceResult{}, fmt.Errorf("billing service tier must be default, fast, or flex")
	}
	trace := TraceResult{
		BillingUnit:  BillingUnitToken,
		RequestRules: append([]RequestRuleTrace(nil), requestRules...),
	}
	headers := normalizeHeaders(request.Headers)
	imageCount := 1
	if usedVars["image_count"] {
		if request.ImageCount != nil {
			imageCount = *request.ImageCount
		}
		if imageCount < 1 || imageCount > dto.MaxImageN {
			return 0, trace, fmt.Errorf("image_count must be between 1 and %d", dto.MaxImageN)
		}
		trace.ImageCount = &imageCount
	}

	var pricedImageCount *int
	var executedRules []bool
	var tierConditions map[string]bool
	var conflictingTierConditions bool
	if request.frozenRuleProgram != nil {
		executedRules = make([]bool, len(request.frozenRules))
	}
	env := map[string]any{
		"image_count": float64(imageCount),
		imagePriceQuantityFunction: func(value float64) float64 {
			pricedImageCount = &imageCount
			return value
		},
		frozenTierConditionFunction: func(value bool, predicate string, want bool) bool {
			if tierConditions == nil {
				tierConditions = make(map[string]bool)
			}
			if prior, seen := tierConditions[predicate]; seen && prior != want {
				conflictingTierConditions = true
			}
			tierConditions[predicate] = want
			return value
		},
		"p":            params.P,
		"c":            params.C,
		"len":          params.Len,
		"cr":           params.CR,
		"cc":           params.CC,
		"cc1h":         params.CC1h,
		"cc12h":        params.CC12h,
		"img":          params.Img,
		"img_cr":       params.ImgCR,
		"img_o":        params.ImgO,
		"ai":           params.AI,
		"ai_cr":        params.AICR,
		"service_tier": request.ServiceTier,
		"ao":           params.AO,
		"tier": func(name string, value float64) float64 {
			trace.MatchedTier = name
			trace.Cost = value
			return value
		},
		"fixed": func(amount float64) float64 {
			trace.BillingUnit = BillingUnitRequest
			trace.FixedPrice = &amount
			return amount * 1_000_000
		},
		requestRuleTraceFunction: func(ruleIndex int, matched bool, multiplier float64) float64 {
			if ruleIndex >= 0 && ruleIndex < len(request.frozenRules) {
				executedRules[ruleIndex] = true
				matched = request.frozenRules[ruleIndex].Matched
			}
			if matched && ruleIndex >= 0 && ruleIndex < len(trace.RequestRules) {
				trace.RequestRules[ruleIndex].Matched = true
			}
			if matched {
				return multiplier
			}
			return 1
		},
		requestRuleTraceIntFunction: func(ruleIndex int, matched bool, multiplier int) int {
			if ruleIndex >= 0 && ruleIndex < len(request.frozenRules) {
				executedRules[ruleIndex] = true
				matched = request.frozenRules[ruleIndex].Matched
			}
			if matched && ruleIndex >= 0 && ruleIndex < len(trace.RequestRules) {
				trace.RequestRules[ruleIndex].Matched = true
			}
			if matched {
				return multiplier
			}
			return 1
		},
		"header": func(key string) string {
			return headers[strings.ToLower(strings.TrimSpace(key))]
		},
		"param": func(path string) any {
			path = strings.TrimSpace(path)
			if path == "" || len(request.Body) == 0 {
				return nil
			}
			result := ojson.GetBytes(request.Body, path)
			if !result.Exists() {
				return nil
			}
			return result.Value()
		},
		"u": func(name string) any {
			if request.Usage == nil {
				return nil
			}
			return request.Usage[strings.TrimSpace(name)]
		},
		"has": func(source any, substr string) bool {
			if source == nil || substr == "" {
				return false
			}
			return strings.Contains(fmt.Sprint(source), substr)
		},
		"hour":    func(tz string) int { return pricingTimeInZone(request.PricingTime, tz).Hour() },
		"minute":  func(tz string) int { return pricingTimeInZone(request.PricingTime, tz).Minute() },
		"weekday": func(tz string) int { return int(pricingTimeInZone(request.PricingTime, tz).Weekday()) },
		"month":   func(tz string) int { return int(pricingTimeInZone(request.PricingTime, tz).Month()) },
		"day":     func(tz string) int { return pricingTimeInZone(request.PricingTime, tz).Day() },
		"max":     math.Max,
		"min":     math.Min,
		"abs":     math.Abs,
		"ceil":    math.Ceil,
		"floor":   math.Floor,

		// The frozen CNY/USD context comes from the caller. Without one the
		// call errors instead of falling back to any other value, so a rate
		// misconfiguration surfaces before funds move.
		UsdExchangeRateFunc: func() (float64, error) {
			if request.ExchangeRate == nil {
				return 0, fmt.Errorf("%s() has no frozen exchange-rate context for this billing run", UsdExchangeRateFunc)
			}
			if err := request.ExchangeRate.Validate(); err != nil {
				return 0, err
			}
			return request.ExchangeRate.Rate, nil
		},
	}

	program := entry.prog
	if request.frozenRuleProgram != nil {
		program = request.frozenRuleProgram
	}
	if request.RecordCalculation {
		entry.calculationOnce.Do(func() {
			entry.calculationProgram, entry.calculationNodes, entry.calculationError = compileCalculation(entry.body, entry.version, entry.fixedPricing)
		})
		if entry.calculationError != nil {
			return 0, trace, calculationError{cause: entry.calculationError, phase: "compile"}
		}
		trace.Calculation = NewCalculation()
		trace.Calculation.ExpressionVersion = entry.version
		trace.Calculation.Nodes = entry.calculationNodes
		env["$billing_calculation"] = trace.Calculation
		program = entry.calculationProgram
	}
	out, err := expr.Run(program, env)
	trace.Calculation.protectValues()
	if err != nil {
		if request.RecordCalculation {
			return 0, trace, calculationError{cause: err, phase: "run"}
		}
		return 0, trace, fmt.Errorf("expr run error: %w", err)
	}
	// An unmatched trace also represents a skipped multiplier. Only a rule
	// executed on the reconstructed path provides evidence about its predicate.
	if conflictingTierConditions {
		return 0, trace, fmt.Errorf("frozen tier path disagrees on a shared condition")
	}
	for i, ran := range executedRules {
		if want, shared := tierConditions[request.frozenRules[i].Cond]; ran && shared && want != request.frozenRules[i].Matched {
			return 0, trace, fmt.Errorf("frozen tier and request multiplier disagree on their shared condition")
		}
	}
	f, ok := out.(float64)
	if !ok {
		return 0, trace, fmt.Errorf("expr result is %T, want float64", out)
	}
	if trace.Calculation != nil {
		if trace.BillingUnit == BillingUnitRequest {
			trace.Calculation.BillingUnit = trace.BillingUnit
			trace.Calculation.ImageCount = pricedImageCount
			trace.Calculation.FixedPrice = trace.FixedPrice
		}
		// Tier names are taken only from static literals, never a request value.
		if entry.staticTiers[trace.MatchedTier] {
			trace.Calculation.MatchedTier = trace.MatchedTier
		}
		trace.Calculation.UsageFacts = make(map[string]any)
		for key, value := range request.Usage {
			if calculationValue(value) != "protected" {
				trace.Calculation.UsageFacts[key] = value
			}
		}
		for _, rule := range trace.RequestRules {
			rule.Cond = "protected condition"
			trace.Calculation.RequestRules = append(trace.Calculation.RequestRules, rule)
		}
	}
	return f, trace, nil
}

// pricingTimeInZone resolves the evaluation instant for the time functions.
// An explicit frozen pricing time always wins; without one the functions keep
// reading the current time, preserving native call semantics.
func pricingTimeInZone(pricingTime *time.Time, tz string) time.Time {
	tz = strings.TrimSpace(tz)
	if tz == "" {
		if pricingTime != nil {
			return pricingTime.UTC()
		}
		return time.Now().UTC()
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		if pricingTime != nil {
			return pricingTime.UTC()
		}
		return time.Now().UTC()
	}
	if pricingTime != nil {
		return pricingTime.In(loc)
	}
	return time.Now().In(loc)
}

func normalizeHeaders(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return map[string]string{}
	}
	normalized := make(map[string]string, len(headers))
	for key, value := range headers {
		k := strings.ToLower(strings.TrimSpace(key))
		v := strings.TrimSpace(value)
		if k == "" || v == "" {
			continue
		}
		normalized[k] = v
	}
	return normalized
}
