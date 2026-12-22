package model

import (
	"context"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"golang.org/x/net/idna"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Separate namespace in the existing display-name store. These keys cannot
// match either a normalized historical URL or a channel fallback.
const hostNamePrefix = "domain:"

func validConsumptionHost(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		return ip.String() == host
	}
	if host == "" || len(host) > 253 || strings.HasPrefix(host, ".") || strings.Contains(host, "..") || strings.HasSuffix(host, ".") {
		return false
	}
	h, err := idna.Lookup.ToASCII(host)
	return err == nil && h == host
}

func ConsumptionHost(address string) string {
	if !validBillingURLGroupKey(address) {
		return ""
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" {
		return ""
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	h, err := idna.Lookup.ToASCII(host)
	if err != nil || !validConsumptionHost(h) {
		return ""
	}
	return h
}

// Use the same default endpoint as balance inventory, including NULL base URLs.
// This is a report label only. Historical URL keys and receipt matching never change.
func currentUpstreamURL(channel Channel) (string, string) {
	if channel.BaseURL == nil {
		base := constant.GetChannelBaseURL(channel.Type)
		channel.BaseURL = &base
	}
	return billingURLGroupIdentity(channel, true, channel.Id)
}

// Freeze the current channel grouping for a selection, including export retries.
// Only deleted channels may use their historical addresses. Restrict both the
// channel and the address when filtering those rows, since either can be shared.
func (s *ConsumptionSelection) selectUpstreamHosts(db *gorm.DB) error {
	scope := *s
	scope.Filter.Host = ""
	pairs := scope.factScope(db, "consumption_daily").Where("(upstream_rows>0 OR upstream_pending>0)").Distinct("channel_id", "address_id")
	var rows []struct {
		ChannelID   int
		AddressID   int64
		CurrentID   *int
		ChannelType int
		ChannelName string
		BaseURL     *string
		URLKey      string
	}
	err := db.Table("(?) AS u", pairs).
		Select("u.channel_id,u.address_id,c.id AS current_id,c.type AS channel_type,c.name AS channel_name,c.base_url,a.url_key").
		Joins("LEFT JOIN channels AS c ON c.id=u.channel_id").
		Joins("LEFT JOIN provider_url_group_display_names AS a ON a.id=u.address_id AND c.id IS NULL").
		Scan(&rows).Error
	if err != nil {
		return err
	}
	s.Hosts = make(map[int]string)
	s.channelNames = make(map[int]string)
	deleted := map[int]bool{}
	addresses := map[int64]bool{}
	for _, row := range rows {
		if row.CurrentID == nil {
			if s.Filter.Host != "" && ConsumptionHost(row.URLKey) == s.Filter.Host {
				deleted[row.ChannelID] = true
				addresses[row.AddressID] = true
			}
			continue
		}
		key, _ := currentUpstreamURL(Channel{Id: row.ChannelID, Type: row.ChannelType, BaseURL: row.BaseURL})
		host := ConsumptionHost(key)
		if s.Filter.Host == "" || host == s.Filter.Host {
			s.Hosts[row.ChannelID] = host
			s.channelNames[row.ChannelID] = strings.TrimSpace(row.ChannelName)
		}
	}
	s.Deleted = slices.Sorted(maps.Keys(deleted))
	s.Addresses = slices.Sorted(maps.Keys(addresses))
	return nil
}

func ConsumptionHostNames(ctx context.Context) (map[string]string, error) {
	var rows []ProviderURLGroupDisplayName
	names := map[string]string{}
	err := DB.WithContext(ctx).Select("id,url_key,name").Where("url_key LIKE ? AND name<>?", hostNamePrefix+"%", "").FindInBatches(&rows, 500, func(tx *gorm.DB, _ int) error {
		for _, r := range rows {
			names[strings.TrimPrefix(r.URLKey, hostNamePrefix)] = r.Name
		}
		return nil
	}).Error
	return names, err
}

func SaveConsumptionHostName(ctx context.Context, actor int, host, name string) error {
	name = strings.TrimSpace(name)
	if actor <= 0 || !validConsumptionHost(host) || utf8.RuneCountInString(name) > MaxProviderURLGroupNameLength {
		return ErrConsumptionScope
	}
	key := hostNamePrefix + host
	row := ProviderURLGroupDisplayName{URLKey: key, URLHash: providerURLGroupHash(key), Name: name, CreatedBy: actor, UpdatedBy: actor}
	return DB.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "url_hash"}}, DoUpdates: clause.Assignments(map[string]any{"name": name, "updated_by": actor, "updated_at": common.GetTimestamp()})}).Create(&row).Error
}
