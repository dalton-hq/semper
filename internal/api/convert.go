package api

import (
	"encoding/json"
	"strings"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/receipt"
)

// BotKey is "<provider>:<provider bot id>" (proto convention).
func BotKey(p provider.ID, botID string) string { return string(p) + ":" + botID }

// SplitBotKey reverses BotKey.
func SplitBotKey(key string) (provider.ID, string, bool) {
	p, id, ok := strings.Cut(key, ":")
	return provider.ID(p), id, ok && p != "" && id != ""
}

func ts(t time.Time) *timestamppb.Timestamp {
	if t.IsZero() {
		return nil
	}
	return timestamppb.New(t)
}

func tsPtr(t *time.Time) *timestamppb.Timestamp {
	if t == nil {
		return nil
	}
	return timestamppb.New(*t)
}

var botHealth = map[string]semperv1.BotHealth{
	engine.HealthIdle: semperv1.BotHealth_BOT_HEALTH_IDLE, engine.HealthWorking: semperv1.BotHealth_BOT_HEALTH_WORKING,
	engine.HealthNeedsYou: semperv1.BotHealth_BOT_HEALTH_NEEDS_YOU, engine.HealthMissed: semperv1.BotHealth_BOT_HEALTH_MISSED,
	engine.HealthDegraded: semperv1.BotHealth_BOT_HEALTH_DEGRADED,
}

func toBot(b engine.BotRow, openInterrupts int, compliance float64) *semperv1.Bot {
	members := make([]string, len(b.MemberIDs))
	for i, id := range b.MemberIDs {
		members[i] = BotKey(b.Provider, id)
	}
	out := &semperv1.Bot{
		BotKey: BotKey(b.Provider, b.BotID), Provider: string(b.Provider), ProviderBotId: b.BotID,
		Name: b.Name, Title: b.Title, Description: b.Description,
		IsGroup: b.IsGroup, MemberBotKeys: members, Health: botHealth[b.Health],
		LastActivityAt: tsPtr(b.LastActivityAt), OpenRunId: b.OpenRunID, OpenInterrupts: int32(openInterrupts),
		ReceiptCompliance: compliance, Gone: b.Gone, Hidden: b.Hidden, Running: b.Running,
	}
	if len(b.Routines) > 0 {
		out.Routines = toRoutines(b.Routines)
	}
	if out.Name == "" {
		out.Name = b.BotID
	}
	out.AppBotId, out.Route = reportedBy(b)
	return out
}

// reportedBy is an agent's id in its own app and how words reach it, for one
// that reports to Semper (DECISIONS 175, 198). Both empty for any other.
func reportedBy(b engine.BotRow) (appID, route string) {
	if !engine.Echoes(b.Provider) || len(b.Raw) == 0 {
		return "", ""
	}
	var raw struct {
		AppID string `json:"app_id"`
		Route string `json:"route"`
	}
	_ = json.Unmarshal(b.Raw, &raw)
	return raw.AppID, raw.Route
}

func toBotRoute(b engine.BotRow) string { _, route := reportedBy(b); return route }

var runState = map[string]semperv1.RunState{
	engine.RunSending: semperv1.RunState_RUN_STATE_SENDING, engine.RunRunning: semperv1.RunState_RUN_STATE_RUNNING,
	engine.RunWaitingHuman: semperv1.RunState_RUN_STATE_WAITING_HUMAN, engine.RunSucceeded: semperv1.RunState_RUN_STATE_SUCCEEDED,
	engine.RunFailed: semperv1.RunState_RUN_STATE_FAILED, engine.RunSettled: semperv1.RunState_RUN_STATE_SETTLED,
}

// storedSentTrigger is the word runs.trigger stores for a run sent from the
// app: the one 0001_init.sql allows (engine.RunTriggerSent, DECISIONS 070).
const storedSentTrigger = engine.RunTriggerSent

var runTrigger = map[string]semperv1.RunTrigger{
	"unknown": semperv1.RunTrigger_RUN_TRIGGER_UNKNOWN, "user": semperv1.RunTrigger_RUN_TRIGGER_USER,
	"schedule": semperv1.RunTrigger_RUN_TRIGGER_SCHEDULE, "event": semperv1.RunTrigger_RUN_TRIGGER_EVENT,
	"bot": semperv1.RunTrigger_RUN_TRIGGER_BOT, storedSentTrigger: semperv1.RunTrigger_RUN_TRIGGER_SEMPER,
}

var runRating = map[string]semperv1.RunRating{
	provider.RatingGood: semperv1.RunRating_RUN_RATING_GOOD, provider.RatingNotGood: semperv1.RunRating_RUN_RATING_NOT_GOOD,
}

var receiptStatus = map[receipt.Status]semperv1.ReceiptStatus{
	receipt.StatusOK: semperv1.ReceiptStatus_RECEIPT_STATUS_OK, receipt.StatusPartial: semperv1.ReceiptStatus_RECEIPT_STATUS_PARTIAL,
	receipt.StatusFailed: semperv1.ReceiptStatus_RECEIPT_STATUS_FAILED, receipt.StatusBlocked: semperv1.ReceiptStatus_RECEIPT_STATUS_BLOCKED,
}

func toRun(r engine.RunRow, arts []engine.ArtifactRow) *semperv1.Run {
	out := &semperv1.Run{
		Id: r.ID, BotKey: BotKey(r.Provider, r.BotID), State: runState[r.State], Trigger: runTrigger[r.Trigger],
		Summary: r.Summary, DutyId: r.DutyID, Partial: r.Partial, OpenedAt: ts(r.OpenedAt), LastActivityAt: ts(r.LastActivityAt),
		ClosedAt: tsPtr(r.ClosedAt), ReceiptError: r.ReceiptError, MessageCount: int32(r.MessageCount),
		Source: semperv1.RunSource_RUN_SOURCE_INFERRED, Rating: runRating[r.Rating], HookId: r.HookID, ChatId: r.ChatID,
	}
	if r.Source == "receipt" {
		out.Source = semperv1.RunSource_RUN_SOURCE_RECEIPT
	}
	for _, a := range arts {
		out.Artifacts = append(out.Artifacts, &semperv1.Artifact{Id: a.ID, Kind: a.Kind, Url: a.URL, Title: a.Title})
	}
	if r.Usage != nil { // only what the provider reported (DECISIONS 217)
		out.Usage = toUsage(*r.Usage)
	}
	if r.StartedBy != nil { // DECISIONS 216
		out.StartedBy = &semperv1.RunStarter{Kind: r.StartedBy.Kind, Id: r.StartedBy.ID, Name: r.StartedBy.Name}
	}
	if len(r.Receipt) > 0 {
		var rc receipt.Receipt
		if json.Unmarshal(r.Receipt, &rc) == nil {
			pr := &semperv1.Receipt{V: int32(rc.V), Status: receiptStatus[rc.Status], Summary: rc.Summary}
			if rc.Duty != nil {
				pr.DutyId = *rc.Duty
			}
			if rc.Needs != nil {
				pr.Needs = *rc.Needs
			}
			for _, a := range rc.Artifacts {
				pr.Artifacts = append(pr.Artifacts, &semperv1.Artifact{Kind: a.Kind, Url: a.URL, Title: a.Title})
			}
			out.Receipt = pr
		}
	}
	return out
}

func toUsage(t fact.Tokens) *semperv1.RunUsage {
	return &semperv1.RunUsage{InputTokens: t.Input, OutputTokens: t.Output, CacheReadTokens: t.CacheRead, CacheWriteTokens: t.CacheWrite}
}

var interruptKind = map[string]semperv1.InterruptKind{
	engine.KindApproval: semperv1.InterruptKind_INTERRUPT_KIND_APPROVAL, engine.KindMissedDuty: semperv1.InterruptKind_INTERRUPT_KIND_MISSED_DUTY,
	engine.KindQuestion: semperv1.InterruptKind_INTERRUPT_KIND_QUESTION, engine.KindFailedRun: semperv1.InterruptKind_INTERRUPT_KIND_FAILED_RUN,
	engine.KindProviderDown: semperv1.InterruptKind_INTERRUPT_KIND_PROVIDER_DOWN,
	engine.KindHook:         semperv1.InterruptKind_INTERRUPT_KIND_HOOK,
}

var interruptState = map[string]semperv1.InterruptState{
	engine.IntOpen: semperv1.InterruptState_INTERRUPT_STATE_OPEN, engine.IntSnoozed: semperv1.InterruptState_INTERRUPT_STATE_SNOOZED,
	engine.IntResolving: semperv1.InterruptState_INTERRUPT_STATE_RESOLVING, engine.IntResolved: semperv1.InterruptState_INTERRUPT_STATE_RESOLVED,
	engine.IntDismissed: semperv1.InterruptState_INTERRUPT_STATE_DISMISSED, engine.IntExpired: semperv1.InterruptState_INTERRUPT_STATE_EXPIRED,
}

func toInterrupt(in engine.InterruptRow) *semperv1.Interrupt {
	out := &semperv1.Interrupt{
		Id: in.ID, Kind: interruptKind[in.Kind], State: interruptState[in.State], RunId: in.RunID, DutyId: in.DutyID,
		Title: in.Title, CreatedAt: ts(in.CreatedAt), DeadlineAt: tsPtr(in.DeadlineAt), SnoozedUntil: tsPtr(in.SnoozedUntil),
		ResolvedAt: tsPtr(in.ResolvedAt), Resolution: in.Resolution, Error: refusalWords(in.Provider, in.Error), Resolvable: in.Resolvable,
		DutyDueAt: tsPtr(in.DutyDueAt), DeadlineHard: engine.DeadlineHard(in), RemindedAt: tsPtr(in.RemindedAt),
	}
	if in.Hook != nil {
		out.Hook = &semperv1.HookItem{Face: in.Hook.Face, HookId: in.Hook.HookID, EventIds: in.Hook.EventIDs, MailboxId: in.Hook.MailboxID}
	}
	if in.BotID != "" {
		out.BotKey = BotKey(in.Provider, in.BotID)
	}
	for _, d := range in.Details {
		out.Details = append(out.Details, &semperv1.Detail{Key: d.Key, Value: d.Value})
	}
	return out
}

var messageRole = map[string]semperv1.MessageRole{
	fact.RoleUser: semperv1.MessageRole_MESSAGE_ROLE_USER, fact.RoleBot: semperv1.MessageRole_MESSAGE_ROLE_BOT,
	fact.RoleSystem: semperv1.MessageRole_MESSAGE_ROLE_SYSTEM, fact.RoleApproval: semperv1.MessageRole_MESSAGE_ROLE_APPROVAL,
	fact.RoleOther: semperv1.MessageRole_MESSAGE_ROLE_OTHER,
}

func toMessage(m engine.MessageRow) *semperv1.Message {
	out := &semperv1.Message{
		EntryId: m.EntryID, RunId: m.RunID, Role: messageRole[m.Role], Text: m.Text, At: ts(m.At),
		AtSource: semperv1.TimeSource_TIME_SOURCE_ENTRY, ReplyToEntryId: m.ReplyToID, Via: m.Via, Author: m.Author,
		Held: m.Held, Handoffs: toHandoffs(m.Handoffs), HookId: m.HookID, KeepGoing: keepGoingKind[m.KeepGoing],
		HandedAt: ts(m.HandedAt), Asked: m.Asked,
	}
	for _, st := range m.Steps { // DECISIONS 215
		out.Steps = append(out.Steps, &semperv1.ToolStep{Tool: st.Tool, Target: st.Target, CallId: st.CallID, Result: st.Result, Failed: st.Failed})
	}
	if m.AtSource == fact.AtSeen {
		out.AtSource = semperv1.TimeSource_TIME_SOURCE_SEEN
	}
	if m.AuthorID != "" { // a member's reply in a group chat (DECISIONS 124)
		out.AuthorBotKey = BotKey(m.Provider, m.AuthorID)
	}
	if len(m.Approval) > 0 {
		var a fact.Ask
		if json.Unmarshal(m.Approval, &a) == nil {
			status := a.Status
			if status == "" {
				status = "answered"
				if a.Open {
					status = "open"
				}
			}
			card := &semperv1.ApprovalCard{ApprovalKind: a.Kind, Status: status, Truncated: a.Truncated, Resolvable: a.Resolvable}
			for _, d := range a.Details {
				card.Details = append(card.Details, &semperv1.Detail{Key: d.Key, Value: d.Value})
			}
			out.Approval = card
		}
	}
	return out
}

var providerHealth = map[string]semperv1.ProviderHealth{
	"ok": semperv1.ProviderHealth_PROVIDER_HEALTH_OK, "degraded": semperv1.ProviderHealth_PROVIDER_HEALTH_DEGRADED,
	"auth_expired": semperv1.ProviderHealth_PROVIDER_HEALTH_AUTH_EXPIRED, "disconnected": semperv1.ProviderHealth_PROVIDER_HEALTH_DISCONNECTED,
	"asleep": semperv1.ProviderHealth_PROVIDER_HEALTH_ASLEEP,
}

func toProvider(r engine.ProviderRow, info ProviderInfo) *semperv1.ProviderStatus {
	h := providerHealth[r.Health] // unspecified when unknown: say nothing rather than guess
	return &semperv1.ProviderStatus{Provider: string(r.Provider), Health: h, Reason: r.Reason, LastOkAt: tsPtr(r.LastOKAt),
		CredentialSource: info.CredentialSource, Address: info.Address, WorkspaceId: info.Workspace}
}
