package service

import (
	"context"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// The existing scheduler supplies now and owns preferences, recipients and
// deduplication. There is no date override for historical builds.
func PrepareConsumptionMail(ctx context.Context, r model.ConsumptionReader, actor int, kind, language string, now time.Time) (string, renderedUsageReportMail, error) {
	day := now.In(model.UsageAnalyticsZone()).Add(-6*time.Hour).AddDate(0, 0, -1).Format(time.DateOnly)
	period, err := model.ResolveUsageAnalyticsPeriod(model.UsageAnalyticsPeriodDay, day, now.Unix())
	if err != nil {
		return "", renderedUsageReportMail{}, err
	}
	f := model.ConsumptionFilter{Start: period.StartTimestamp, End: period.EndTimestamp, Group: "total"}
	switch kind {
	case model.PersonalUsageReportMail:
		f.View = "self"
		f.UserID = actor
	case model.PlatformUsageReportMail, model.CustomerStatusReportMail:
		f.View = "admin"
	default:
		return "", renderedUsageReportMail{}, model.ErrConsumptionScope
	}
	if language != "en" && language != "zh" {
		return "", renderedUsageReportMail{}, model.ErrConsumptionScope
	}
	s, err := r.Select(ctx, actor, f, now.Unix())
	if err != nil || len(s.Pins) == 0 {
		return "", renderedUsageReportMail{}, err
	}
	if err := r.Validate(ctx, actor, s, true); err != nil {
		return "", renderedUsageReportMail{}, err
	}
	l := reportLanguage(language)
	subject := l.label("Daily consumption", "消费日报")
	var body strings.Builder
	fmt.Fprintf(&body, "<p>%s · %s</p>", day, html.EscapeString(l.status(s.Calendar[0])))
	field := func(label string, v any) {
		fmt.Fprintf(&body, "<p>%s · %s</p>", html.EscapeString(label), html.EscapeString(fmt.Sprint(v)))
	}
	if kind == model.CustomerStatusReportMail {
		subject = l.label("Customer activity", "客户情况")
		a, err := r.AccountStatus(ctx, actor, s)
		if err != nil {
			return "", renderedUsageReportMail{}, err
		}
		field(l.label("New accounts", "新增账户"), a.NewAccounts)
		field(l.label("Enabled", "已启用"), a.EnabledAccounts)
		field(l.label("Disabled", "已禁用"), a.DisabledAccounts)
		field(l.label("Non-positive balances", "余额非正"), a.NonPositiveWallets)
		field(l.label("Low positive balances", "余额偏低"), a.PositiveLowWallets)
		field(l.label("Active customers", "消费客户"), a.AccountsWithCalls)
		field(l.label("Active new accounts", "新增消费账户"), a.NewAccountsWithCalls)
	} else {
		page, _, err := r.Read(ctx, actor, s, model.ConsumptionCursor{}, 1, &model.ConsumptionNames{})
		if err != nil {
			return "", renderedUsageReportMail{}, err
		}
		d := page.Calendar[0]
		if len(page.Rows) == 0 && !d.Gap && d.Unassigned == 0 {
			return "", renderedUsageReportMail{}, nil
		}
		if f.View == "admin" && page.Active != nil {
			field(l.label("Active customers", "消费客户"), *page.Active)
		}
		display := currentConsumptionDisplay()
		if !display.valid() {
			return "", renderedUsageReportMail{}, ErrConsumptionDisplayUnavailable
		}
		for _, row := range page.Rows {
			display.project(row.Charge)
			keys, values := l.record(row, false, false)
			for i, v := range values {
				if v != "" && i > 0 {
					field(keys[i], v)
				}
			}
		}
	}
	if err := r.Validate(ctx, actor, s, true); err != nil {
		return "", renderedUsageReportMail{}, err
	}
	return usageReportMailKey(kind, f.Start, f.UserID), renderedUsageReportMail{subject: subject + " · " + day, body: body.String()}, nil
}

func queueConsumptionMail(ctx context.Context, now time.Time) (bool, error) {
	if model.BillingStatementsPaused() || !model.DailyReportSourceSupported() {
		return false, nil
	}
	transport, err := common.LoadMailTransport(ctx)
	if err != nil || transport.Validate() != nil {
		return false, err
	}
	day := now.In(model.UsageAnalyticsZone()).Add(-6*time.Hour).AddDate(0, 0, -1).Format(time.DateOnly)
	period, err := model.ResolveUsageAnalyticsPeriod(model.UsageAnalyticsPeriodDay, day, now.Unix())
	if err != nil {
		return false, err
	}
	prefs, err := model.LoadMailPreferences(ctx)
	if err != nil {
		return false, err
	}
	eligible := time.Unix(period.StartTimestamp+30*3600, 0)
	reader := model.ScheduledConsumptionReader()
	queued := false
	send := func(actor model.User, kind string, owner int, to []string) error {
		lang := "zh"
		if strings.HasPrefix(actor.GetSetting().Language, "en") {
			lang = "en"
		}
		key, mail, err := PrepareConsumptionMail(ctx, reader, actor.Id, kind, lang, now)
		if err != nil || key == "" {
			return err
		}
		opened, err := model.OpenResourceAlert(ctx, model.ResourceAlertEpisode{OpenKey: &key, Resource: kind, MailUserID: owner, OpenedAt: period.StartTimestamp, Subject: mail.subject, BodyHTML: mail.body}, to)
		queued = queued || opened
		return err
	}
	var deliveryErr error
	for _, item := range []struct {
		kind string
		pref model.MailType
	}{{model.PlatformUsageReportMail, model.MailPlatformUsage}, {model.CustomerStatusReportMail, model.MailCustomerStatus}} {
		if !prefs.Allows(item.pref, eligible) {
			continue
		}
		var existing model.ResourceAlertEpisode
		q := model.DB.WithContext(ctx).Select("id").Where("open_key=?", usageReportMailKey(item.kind, period.StartTimestamp, 0)).Limit(1).Find(&existing)
		if q.Error != nil {
			return queued, q.Error
		}
		if existing.ID != 0 {
			continue
		}
		to, err := model.GetOperationsMailRecipients(ctx)
		if err != nil {
			return queued, err
		}
		if len(to) == 0 {
			break
		}
		var actor model.User
		if err := model.DB.WithContext(ctx).Select("id,setting").Where("role=? AND status=?", common.RoleRootUser, common.UserStatusEnabled).First(&actor).Error; err != nil {
			return queued, err
		}
		if err := send(actor, item.kind, 0, to); err != nil {
			deliveryErr = err
		}
	}
	if prefs.Allows(model.MailPersonalUsage, eligible) {
		var after int
		// Keep the existing per-run allowance even when skipping invalid addresses.
		for remaining := 100; remaining > 0; {
			users, err := model.ConsumptionMailUsers(ctx, period.StartTimestamp, after, remaining)
			if err != nil {
				return queued, errors.Join(deliveryErr, err)
			}
			if len(users) == 0 {
				break
			}
			for _, user := range users {
				after = user.Id
				if !common.IsBareMailAddress(user.Email) {
					continue
				}
				remaining--
				if err := send(user, model.PersonalUsageReportMail, user.Id, []string{user.Email}); err != nil {
					if ctx.Err() != nil {
						return queued, ctx.Err()
					}
					deliveryErr = err
				}
			}
		}
	}
	return queued, deliveryErr
}
