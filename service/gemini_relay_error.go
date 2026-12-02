package service

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
)

type geminiError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Status  string `json:"status"`
}

type geminiErrorResponse struct {
	Error geminiError `json:"error"`
}

func GeminiRelayError(ctx context.Context, resp *http.Response, statusCodeMapping string) *types.NewAPIError {
	var upstream geminiError
	apiError := relayErrorHandler(ctx, resp, false, func(raw json.RawMessage) {
		if err := common.Unmarshal(raw, &upstream); err != nil {
			upstream = geminiError{}
		}
	})
	ResetStatusCode(apiError, statusCodeMapping)
	if upstream.Code == apiError.StatusCode && apiError.StatusCode == resp.StatusCode {
		switch upstream.Status {
		case "CANCELLED", "UNKNOWN", "INVALID_ARGUMENT", "DEADLINE_EXCEEDED", "NOT_FOUND",
			"ALREADY_EXISTS", "PERMISSION_DENIED", "RESOURCE_EXHAUSTED", "FAILED_PRECONDITION",
			"ABORTED", "OUT_OF_RANGE", "UNIMPLEMENTED", "INTERNAL", "UNAVAILABLE", "DATA_LOSS", "UNAUTHENTICATED":
			apiError.GeminiStatus = upstream.Status
		}
	}
	return apiError
}

func GeminiErrorResponse(apiError *types.NewAPIError, upstreamURLs ...string) geminiErrorResponse {
	message := apiError.MaskSensitiveError(upstreamURLs...)
	status := apiError.GeminiStatus
	if status == "" {
		switch apiError.StatusCode {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			status = "INVALID_ARGUMENT"
		case http.StatusUnauthorized:
			status = "UNAUTHENTICATED"
		case http.StatusForbidden:
			status = "PERMISSION_DENIED"
		case http.StatusNotFound:
			status = "NOT_FOUND"
		case http.StatusConflict:
			status = "ABORTED"
		case http.StatusPreconditionFailed:
			status = "FAILED_PRECONDITION"
		case http.StatusRequestedRangeNotSatisfiable:
			status = "OUT_OF_RANGE"
		case http.StatusTooManyRequests:
			status = "RESOURCE_EXHAUSTED"
		case 499:
			status = "CANCELLED"
		case http.StatusNotImplemented:
			status = "UNIMPLEMENTED"
		case http.StatusBadGateway, http.StatusServiceUnavailable:
			status = "UNAVAILABLE"
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			status = "DEADLINE_EXCEEDED"
		default:
			status = "INTERNAL"
		}
	}
	return geminiErrorResponse{Error: geminiError{Code: apiError.StatusCode, Message: message, Status: status}}
}
