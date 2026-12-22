package controller

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// The view and operation are fixed when registering the route.
// View belongs to the route. Neither cursors nor administrative operations
// are valid parameters on the interactive endpoint.
func ConsumptionReport(reader model.ConsumptionReader, view string) gin.HandlerFunc {
	return consumptionHandler(reader, view, http.MethodGet)
}

func ConsumptionExport(reader model.ConsumptionReader, view string) gin.HandlerFunc {
	return consumptionHandler(reader, view, http.MethodPost)
}

func consumptionHandler(reader model.ConsumptionReader, view, method string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != method {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		query, err := url.ParseQuery(c.Request.URL.RawQuery)
		if err != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		for key, values := range query {
			switch key {
			case "host", "pending_only":
				if view != "upstream" {
					c.AbortWithStatus(http.StatusBadRequest)
					return
				}
			case "order", "metric", "compare_from", "asc":
				if method != http.MethodGet {
					c.AbortWithStatus(http.StatusBadRequest)
					return
				}
			case "snapshot":
				if method != http.MethodPost {
					c.AbortWithStatus(http.StatusBadRequest)
					return
				}
			case "format":
				if method != http.MethodPost || len(values) != 1 ||
					!(values[0] == "statement" && view != "upstream" || values[0] == "detail" && view != "self") {
					c.AbortWithStatus(http.StatusBadRequest)
					return
				}
			case "unnamed_key", "dispatch", "start", "end", "user_id", "app_id", "token_id", "token_name", "model", "group", "version", "channel_id", "address_id", "provider", "protocol", "page", "page_size":
			default:
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			if len(values) != 1 || values[0] == "" || (view == "self" && key == "user_id") {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
		}
		params := struct {
			model.ConsumptionFilter
			Page int `form:"page,default=1"`
			Size int `form:"page_size,default=25"`
		}{}
		if c.ShouldBindQuery(&params) != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		if (query.Has("user_id") && params.UserID <= 0) || (query.Has("app_id") && params.AppID <= 0) || (query.Has("token_id") && params.TokenID <= 0) || (query.Has("channel_id") && params.ChannelID <= 0) || (query.Has("address_id") && params.AddressID <= 0) {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		params.View = view
		if method == http.MethodPost {
			if params.Group == "dispatch" {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			lang := "en"
			if len(c.GetHeader("Accept-Language")) >= 2 && c.GetHeader("Accept-Language")[:2] == "zh" {
				lang = "zh"
			}
			var job *model.CustomerExportJob
			if query.Get("format") == "statement" {
				var input struct {
					SummaryColumns []string `json:"summary_columns"`
					DetailColumns  []string `json:"detail_columns"`
					SummaryOnly    bool     `json:"summary_only"`
					Coverage       string   `json:"coverage"`
				}
				err = common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10), &input)
				if err != nil {
					c.AbortWithStatus(http.StatusBadRequest)
					return
				}
				job, err = service.SubmitCustomerStatement(c.Request.Context(), c.GetInt("id"), params.ConsumptionFilter, lang, query.Get("snapshot"), model.CustomerStatementOptions{
					SummaryColumns: input.SummaryColumns, DetailColumns: input.DetailColumns, SummaryOnly: input.SummaryOnly, Coverage: input.Coverage,
				})
			} else if query.Get("format") == "detail" {
				var input struct {
					DetailColumns []string `json:"detail_columns"`
				}
				if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10), &input) != nil {
					c.AbortWithStatus(http.StatusBadRequest)
					return
				}
				job, err = service.SubmitConsumptionDetailExport(c.Request.Context(), c.GetInt("id"), params.ConsumptionFilter, lang, query.Get("snapshot"), input.DetailColumns)
			} else {
				job, err = service.SubmitConsumptionExport(c.Request.Context(), c.GetInt("id"), params.ConsumptionFilter, lang, query.Get("snapshot"))
			}
			if errors.Is(err, service.ErrCustomerExportInvalidRequest) {
				c.AbortWithStatus(http.StatusBadRequest)
				return
			}
			if errors.Is(err, model.ErrConsumptionChanged) {
				c.AbortWithStatus(http.StatusConflict)
				return
			}
			if errors.Is(err, model.ErrConsumptionScope) {
				c.AbortWithStatus(http.StatusForbidden)
				return
			}
			if err != nil {
				respondCustomerExportError(c, err)
				return
			}
			c.JSON(http.StatusAccepted, gin.H{"success": true, "data": customerExportView(c, job)})
			return
		}
		result, err := service.ReadConsumptionReport(c.Request.Context(), reader, c.GetInt("id"), params.ConsumptionFilter, common.GetTimestamp(), params.Page, params.Size, query.Get("version"))
		switch {
		case errors.Is(err, model.ErrConsumptionScope):
			c.AbortWithStatus(http.StatusForbidden)
		case errors.Is(err, model.ErrConsumptionChanged):
			c.AbortWithStatus(http.StatusConflict)
		case err != nil:
			c.AbortWithStatus(http.StatusServiceUnavailable)
		default:
			if view != "self" && c.GetInt("role") == common.RoleRootUser && (params.Group == "total" || params.Group == "channel") {
				if err := reader.RebuildStatuses(c.Request.Context(), result.Calendar); errors.Is(err, model.ErrConsumptionChanged) {
					c.AbortWithStatus(http.StatusConflict)
					return
				} else if err != nil {
					c.AbortWithStatus(http.StatusServiceUnavailable)
					return
				}
			}
			common.ApiSuccess(c, result)
		}
	}
}
