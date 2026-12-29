package model

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestChannelTPMLegacyRowMigration(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres", "mysql"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "channel.db"))
			case "postgres":
				if os.Getenv("TEST_POSTGRES_DSN") == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(os.Getenv("TEST_POSTGRES_DSN"))
			case "mysql":
				if os.Getenv("TEST_MYSQL_DSN") == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
			}
			prefix := fmt.Sprintf("tpm_%d_", time.Now().UnixNano())
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: prefix}})
			require.NoError(t, err)
			sqlDB, err := db.DB()
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, sqlDB.Close()) })

			type legacyChannel struct {
				Id  int
				Key string `gorm:"not null"`
			}
			legacy := db.Table(prefix + "channels")
			require.NoError(t, legacy.Migrator().CreateTable(&legacyChannel{}))
			t.Cleanup(func() { assert.NoError(t, db.Migrator().DropTable(prefix+"channels")) })
			old := legacyChannel{Key: "fixture"}
			require.NoError(t, legacy.Create(&old).Error)
			require.NoError(t, db.AutoMigrate(&Channel{}))
			var ch Channel
			require.NoError(t, db.First(&ch, old.Id).Error)
			require.NotNil(t, ch.TPMLimit)
			assert.Zero(t, *ch.TPMLimit)
			require.NoError(t, db.Model(&ch).Updates(Channel{TPMLimit: common.GetPointer(MaxChannelTPM)}).Error)
			require.NoError(t, db.AutoMigrate(&Channel{}))
			require.NoError(t, db.Model(&ch).Updates(Channel{Name: "edited"}).Error)
			var saved Channel
			require.NoError(t, db.First(&saved, old.Id).Error)
			require.NotNil(t, saved.TPMLimit)
			assert.Equal(t, MaxChannelTPM, *saved.TPMLimit)
			require.NoError(t, db.Model(&ch).Updates(Channel{TPMLimit: common.GetPointer(int64(0))}).Error)
			require.NoError(t, db.First(&saved, old.Id).Error)
			assert.False(t, saved.LimitsInputTPM())
		})
	}
}
