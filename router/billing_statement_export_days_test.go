package router

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConsumptionCalendarRequiresBillingRead(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}))
	router := gin.New()
	require.NoError(t, model.PrepareConsumption(t.Context(), model.DB, model.DB, time.Now()))
	registerConsumptionRoutes(router.Group("/api"))
	const path = "/api/billing/admin/consumption?start=1788192000&end=1790784000&group=day"

	for _, tc := range []struct {
		name, scope, rejection string
		role                   int
		detailPath             string
	}{
		{name: "administrator with billing read", scope: "billing:read", role: common.RoleAdminUser},
		{name: "administrator missing billing read", scope: "profile:read", role: common.RoleAdminUser, rejection: "ACCESS_TOKEN_SCOPE_DENIED"},
		{name: "customer with billing read", scope: "billing:read", role: common.RoleCommonUser, rejection: "AUTH_INSUFFICIENT_PRIVILEGE"},
		{name: "self detail dates", scope: "usage:read", role: common.RoleCommonUser, detailPath: "/consumption"},
		{name: "self detail dates without scope", scope: "profile:read", role: common.RoleCommonUser, detailPath: "/consumption", rejection: "ACCESS_TOKEN_SCOPE_DENIED"},
		{name: "admin consumption detail dates", scope: "billing:read", role: common.RoleAdminUser, detailPath: "/admin/consumption"},
		{name: "customer denied incomplete entries", scope: "billing:read", role: common.RoleCommonUser, detailPath: "/admin/consumption", rejection: "AUTH_INSUFFICIENT_PRIVILEGE"},
		{name: "administrator missing incomplete entry scope", scope: "profile:read", role: common.RoleAdminUser, detailPath: "/admin/consumption", rejection: "ACCESS_TOKEN_SCOPE_DENIED"},
		{name: "admin detail dates", scope: "billing:read", role: common.RoleAdminUser, detailPath: "/admin/upstream"},
		{name: "customer denied admin detail dates", scope: "billing:read", role: common.RoleCommonUser, detailPath: "/admin/upstream", rejection: "AUTH_INSUFFICIENT_PRIVILEGE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			suffix, err := common.GenerateRandomCharsKey(43)
			require.NoError(t, err)
			raw := model.AccessTokenPrefix + suffix
			user := model.User{Username: tc.name, AffCode: tc.name, Status: common.UserStatusEnabled, Role: tc.role}
			require.NoError(t, model.DB.Create(&user).Error)
			token := model.UserAccessToken{Name: "billing export dates", TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
			require.NoError(t, token.SetScopes([]string{tc.scope}))
			require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
			url := path
			if tc.detailPath != "" {
				url = "/api/billing" + tc.detailPath + "?start=1788192000&end=1790784000&group=detail"
			}
			request := httptest.NewRequest(http.MethodGet, url, nil)
			request.Header.Set("Authorization", "Bearer "+raw)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)

			if tc.rejection == "" {
				assert.Equal(t, http.StatusOK, response.Code)
				assert.Contains(t, response.Body.String(), `"success":true`)
				assert.Contains(t, response.Body.String(), `"published":0`)
				assert.NotContains(t, response.Body.String(), "task_row_id")
				return
			}
			assert.Equal(t, http.StatusForbidden, response.Code)
			assert.Contains(t, response.Body.String(), tc.rejection)
		})
	}
}

func TestConsumptionUsageTokenCannotAccessAdminExport(t *testing.T) {
	setupRelayRouterTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.UserAccessToken{}, &model.AuditLog{}, &model.CustomerExportJob{}))
	user := model.User{Username: "usage-only", AffCode: "pat-export", Status: common.UserStatusEnabled, Role: common.RoleAdminUser}
	require.NoError(t, model.DB.Create(&user).Error)
	suffix, err := common.GenerateRandomCharsKey(43)
	require.NoError(t, err)
	raw := model.AccessTokenPrefix + suffix
	token := model.UserAccessToken{Name: "usage", TokenHash: model.AccessTokenFingerprint(raw), TokenHint: model.AccessTokenHint(raw)}
	require.NoError(t, token.SetScopes([]string{"usage:read"}))
	require.NoError(t, model.CreateUserAccessToken(user.Id, &token, service.AccessTokenMaxPerUser))
	for _, view := range []string{"self", "admin", "upstream"} {
		filter := model.ConsumptionFilter{View: view, UserID: user.Id, Start: 1788192000, End: 1790784000, Group: "day"}
		values, err := common.Marshal(model.CustomerExportFilters{StartTimestamp: filter.Start, EndTimestamp: filter.End, Consumption: &model.ConsumptionSelection{Actor: user.Id, Filter: filter}})
		require.NoError(t, err)
		job := model.CustomerExportJob{UserId: user.Id, TargetUserId: user.Id, JobType: model.CustomerExportJobTypeConsumption, Filters: string(values), JobID: view + "-export", Status: model.CustomerExportJobStatusQueued}
		require.NoError(t, model.DB.Create(&job).Error)
		require.NoError(t, model.AuthorizeCustomerExportJob(t.Context(), &job))
	}
	r := gin.New()
	registerConsumptionRoutes(r.Group("/api"))
	send := func(method, path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/api/billing/"+path, nil)
		request.Header.Set("Authorization", "Bearer "+raw)
		response := httptest.NewRecorder()
		r.ServeHTTP(response, request)
		return response
	}
	list := send("GET", "exports?page_size=1")
	require.Equal(t, http.StatusOK, list.Code)
	assert.Contains(t, list.Body.String(), "self-export")
	assert.Contains(t, list.Body.String(), `"total":1`)
	assert.Equal(t, http.StatusForbidden, send("GET", "admin/customer-exports").Code)
	for _, id := range []string{"admin-export", "upstream-export"} {
		for _, op := range []struct{ method, suffix string }{{"GET", ""}, {"GET", "/download"}, {"POST", "/cancel"}} {
			res := send(op.method, "exports/"+id+op.suffix)
			assert.Equal(t, http.StatusNotFound, res.Code)
			assert.NotContains(t, res.Body.String(), id)
		}
		job, err := model.GetCustomerExportJob(id)
		require.NoError(t, err)
		assert.Equal(t, model.CustomerExportJobStatusQueued, job.Status)
	}
}
