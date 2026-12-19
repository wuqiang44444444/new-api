package model

import (
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/expr-lang/expr/ast"
)

const customerUsagePerImage = BillingReconciliationModePerImage

// A matched tier identifies the executed fixed leaf. A reused tier name is
// sufficient only if every matching fixed leaf uses the same meter.
const (
	usageFixedCall uint8 = 1 << iota
	usageFixedImage
	usageTokenTier
)

func CustomerUsageFixedTierMeter(expression, tier string) string {
	if tier == "" || !billingexpr.UsesFixedPricing(expression) {
		return BillingReconciliationModeUnknown
	}
	program, err := billingexpr.CompileFromCache(expression)
	if err != nil {
		return BillingReconciliationModeUnknown
	}
	meters := customerUsageTierMeters(program.Node(), tier, false) &^ usageTokenTier
	switch meters {
	case usageFixedCall:
		return BillingReconciliationModePerCall
	case usageFixedImage:
		return customerUsagePerImage
	default:
		return BillingReconciliationModeUnknown
	}
}

func customerUsageTierMeters(node ast.Node, tier string, perImage bool) uint8 {
	switch n := node.(type) {
	case *ast.ConditionalNode:
		return customerUsageTierMeters(n.Exp1, tier, perImage) | customerUsageTierMeters(n.Exp2, tier, perImage)
	case *ast.BinaryNode:
		if n.Operator == "*" {
			left, _ := n.Left.(*ast.IdentifierNode)
			right, _ := n.Right.(*ast.IdentifierNode)
			return customerUsageTierMeters(n.Left, tier, perImage || (right != nil && right.Value == "image_count")) |
				customerUsageTierMeters(n.Right, tier, perImage || (left != nil && left.Value == "image_count"))
		}
	case *ast.CallNode:
		if historicalStatementCall(n, "tier", 2) {
			label, _ := n.Arguments[0].(*ast.StringNode)
			price, _ := n.Arguments[1].(*ast.CallNode)
			if label == nil || label.Value != tier {
				return 0
			}
			if price == nil || !historicalStatementCall(price, "fixed", 1) {
				return usageTokenTier
			}
			if perImage {
				return usageFixedImage
			}
			return usageFixedCall
		}
	}
	return 0
}

func customerUsageTierMetersForTask(expression, tier string) uint8 {
	if tier == "" {
		return 0
	}
	program, err := billingexpr.CompileFromCache(expression)
	if err != nil {
		return 0
	}
	return customerUsageTierMeters(program.Node(), tier, false)
}
