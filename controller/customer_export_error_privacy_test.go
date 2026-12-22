package controller

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomerExportInternalErrorsDoNotReachClient(t *testing.T) {
	for _, handle := range []func(*gin.Context, error){respondCustomerExportError} {
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		handle(c, errors.New("database error containing private query details"))
		assert.Equal(t, http.StatusInternalServerError, recorder.Code)
		assert.NotContains(t, recorder.Body.String(), "private query")
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	respondCustomerExportError(c, service.ErrCustomerExportInvalidRequest)
	assert.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestCustomerExportBusyResponseIdentifiesActiveJob(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	respondCustomerExportError(c, model.ErrCustomerExportUserBusy)
	assert.Equal(t, http.StatusConflict, recorder.Code)

	var response struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	assert.Equal(t, "export_user_busy", response.Code)
	assert.Equal(t, "You already have an active export job. Wait for it to finish or cancel it.", response.Message)
}
