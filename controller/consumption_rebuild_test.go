package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestConsumptionRebuildRequest(t *testing.T) {
	for _, tc := range []struct {
		role        int
		query, body string
		code        int
	}{
		{common.RoleCommonUser, "", `{"date":"2020-12-01"}`, 403},
		{common.RoleAdminUser, "", `{"date":"2020-12-01"}`, 403},
		{common.RoleRootUser, "?user_id=3", `{"date":"2020-12-01"}`, 400},
		{common.RoleRootUser, "", `{"date":"2020-12-01","date":"2020-12-02"}`, 400},
		{common.RoleRootUser, "", `{"date":"2020-12-01","end":"2020-12-02"}`, 400},
		{common.RoleRootUser, "", `{"date":"2020-12-01"}{}`, 400},
		{common.RoleRootUser, "", `{"date":"2020-02-30"}`, 400},
		{common.RoleRootUser, "", `{"date":"2999-12-01"}`, 409},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set("role", tc.role)
		c.Set("id", 9)
		c.Request = httptest.NewRequest(http.MethodPost, "/api/billing/admin/reports/rebuild"+tc.query, strings.NewReader(tc.body))
		RebuildConsumptionDay(c)
		assert.Equal(t, tc.code, rec.Code, tc.body)
	}
}
