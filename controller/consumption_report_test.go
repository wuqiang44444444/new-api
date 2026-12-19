package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestConsumptionReadOnlyController(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, db.Migrator().CreateTable(&model.User{}, &model.BillingStatementRetention{}))
	require.NoError(t, db.Create(&model.User{Id: 7, Username: "customer", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}).Error)
	for _, sql := range []string{"CREATE TABLE consumption_opens(day,source,user_id,app_id)",
		"CREATE TABLE consumption_days(day,retry_at,published_at)", "CREATE TABLE consumption_revisions(day,user_id,revision)", "CREATE TABLE consumption_exceptions(day,user_id,level,reason)", "PRAGMA query_only=ON"} {
		require.NoError(t, db.Exec(sql).Error)
	}
	reader := model.NewConsumptionReader(db, 1609430400)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("id", 7); c.Set("role", common.RoleRootUser); c.Next() })
	router.Any("/self", ConsumptionReport(reader, "self"))
	router.GET("/upstream", ConsumptionReport(reader, "upstream"))
	for _, tc := range []struct {
		method, path, extra string
		status              int
	}{
		{"GET", "self", "", 200}, {"GET", "self", "&page=2", 409}, {"GET", "self", "&issue_ref=test", 400}, {"GET", "self", "&cursor=legacy", 400}, {"GET", "self", "&group=issues", 400}, {"GET", "self", "&user_id=8", 400}, {"GET", "self", "&view=upstream", 400}, {"GET", "self", "&channel_id=1", 403}, {"GET", "upstream", "", 403}, {"POST", "self", "&action=rebuild", 405},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, "/"+tc.path+"?start=1609430400&end=1609516800&group=total"+tc.extra, nil))
		require.Equal(t, tc.status, rec.Code, tc.extra)
		if tc.status == 200 {
			assert.Contains(t, rec.Body.String(), "not_started")
			assert.NotContains(t, rec.Body.String(), "quota")
		} else {
			assert.Empty(t, rec.Body.String())
		}
	}

	// A monthly ranking is a GET with metric and sort, never a total query.
	for _, tc := range []struct {
		query  string
		status int
	}{
		{"group=model&metric=calls&asc=false&page=1&page_size=10", 200},
		{"group=key&model=m&metric=prompt_tokens&asc=false&page=1&page_size=10", 200},
		{"group=model&metric=cache_write_1h_tokens&asc=true", 200},
		{"group=model&order=amount", 200},
		{"group=day&order=amount", 200},
		{"group=day&order=amount&metric=calls", 403},
		{"group=model&metric=input", 403},
		{"group=model&metric=calls&metric=prompt_tokens", 400},
		{"group=total&metric=prompt_tokens", 403},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("GET", "/self?start=1609430400&end=1612108800&"+tc.query, nil))
		assert.Equal(t, tc.status, rec.Code, tc.query)
	}
}
