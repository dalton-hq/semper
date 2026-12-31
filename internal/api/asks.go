package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/devices"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
	"github.com/dalton-hq/semper/internal/provider/connector"
	"github.com/dalton-hq/semper/internal/provider/grokofficial/normalize"
	"github.com/dalton-hq/semper/internal/provider/semperbot"
)

// askTakenBack is the status of a question that the program which asked it
// ended: nobody skipped it (DECISIONS 359).
const askTakenBack = "taken_back"

// whyNoPick says why Semper cannot pick an option of a choice (DECISIONS
// 097): only a provider without ChooseMany leaves several picks and steps here.
func whyNoPick(p provider.ID, a fact.Ask) string {
	switch {
	case len(a.Steps) > 0:
		return "Semper cannot answer a choice in steps yet. Reply in words, or answer it in " + appName(p) + "."
	case a.MultiSelect:
		return "Semper cannot pick several options yet. Reply in words, or answer it in " + appName(p) + "."
	case len(a.Options) == 0:
		return "This choice has no options to pick. Reply in words, or answer it in " + appName(p) + "."
	}
	return "Semper cannot pick an option here. Reply in words, or answer it in " + appName(p) + "."
}

// toForm is a form as the API shows it: the fields, never a typed value.
func toForm(f *fact.Form) *semperv1.AskForm {
	if f == nil {
		return nil
	}
	out := &semperv1.AskForm{Title: f.Title, Instruction: f.Instruction, SaveAvailable: f.SaveAvailable, Site: f.Site, Target: f.Target}
	for _, x := range f.Fields {
		field := &semperv1.AskFormField{Id: x.ID, Label: x.Label, Type: x.Type, Required: x.Required, Secret: x.Secret, Options: askOptions(x.Options)}
		if !x.Secret {
			field.DefaultValue = x.Default
		}
		out.Fields = append(out.Fields, field)
	}
	return out
}

// typedAction is the action that fills in each kind of form.
var typedAction = map[string]string{fact.AskSignIn: provider.AnswerSignIn, fact.AskSecret: provider.AnswerGiveSecret}

// toDraft is a draft as the API shows it: never the raw object.
func toDraft(d *fact.Draft) *semperv1.Draft {
	if d == nil {
		return nil
	}
	return &semperv1.Draft{Platform: d.Platform, From: d.From, To: d.To, Cc: d.Cc, Bcc: d.Bcc, Subject: d.Subject, Body: d.Body,
		Signature: d.Signature, InReplyTo: d.InReplyTo, Forwarding: d.Forwarding, FromChoices: d.FromChoices}
}

// appName is the provider's own app, where an ask Semper cannot answer is answered.
func appName(p provider.ID) string {
	switch p {
	case engine.RetiredGrokBot:
		return "Grok Bot"
	case "hermes":
		return "Hermes"
	case "claude":
		return "Claude"
	case "claude-routines":
		return "Claude Code"
	case "claude-desktop":
		return "Claude Desktop"
	case semperbot.ID:
		return "Semper"
	}
	if pl, ok := connector.ByID(p); ok {
		if pl.App != "" {
			return pl.App
		}
		return "the agent's own app"
	}
	return string(p)
}

func whyNotDefault(p provider.ID) string {
	return "Semper cannot answer this kind of ask yet. Answer it in " + appName(p) + "."
}

// whyNotWhole is the line for an approval that is not here whole: nobody says
// yes to what they were not shown, and no other app has it (DECISIONS 408).
const whyNotWhole = "This did not arrive whole, so there is nothing to approve. Dismiss it, and tell the agent to ask again."

// whyBlocked is the line for an agent the dev guardrail blocks (DECISIONS 016).
func whyBlocked(p provider.ID) string {
	return "This dev build answers only the agents you allow. Answer it from the Semper app or in " + appName(p) + "."
}

// parseAsk reads the ask Semper parsed from an entry.
func parseAsk(raw json.RawMessage) (fact.Ask, bool) {
	var a fact.Ask
	if len(raw) == 0 || json.Unmarshal(raw, &a) != nil {
		return fact.Ask{}, false
	}
	return a, true
}

// caps is what a provider's adapter can do; empty when the daemon does not run it.
func (s *Service) caps(p provider.ID) provider.Capabilities {
	if s.opt.Capabilities == nil {
		return provider.Capabilities{}
	}
	return s.opt.Capabilities(p)
}

// askOf turns the ask Semper parsed from an entry into the API's Ask, with the
// actions Semper can take on it now: what the entry offers, intersected with
// what the provider's adapter can do (DECISIONS 060). blocked means the dev
// guardrail refuses this agent: then nothing that writes is offered.
func (s *Service) askOf(p provider.ID, raw json.RawMessage, entryID, hash string, blocked bool) *semperv1.Ask {
	a, ok := parseAsk(raw)
	if !ok {
		return nil
	}
	out := &semperv1.Ask{Kind: a.Kind, EntryId: entryID, EntryHash: hash, Prompt: a.Title, AllowCustom: a.AllowCustom,
		MultiSelect: a.MultiSelect, AnsweredValue: a.Answer, Status: a.Status, Truncated: a.Truncated, Draft: toDraft(a.Draft), Form: toForm(a.Form)}
	// asked: an approval an agent asked for in Semper, not one its own app shows (DECISIONS 408).
	platform, reports := connector.ByID(p)
	asked := reports && a.Kind == fact.AskPermission
	// Skipped: a choice closed with no answer, or a sign-in dismissed. An own
	// program closes what it asked only by taking it back.
	out.Skipped = !a.Open && a.Answer == "" && (a.Kind == fact.AskChoice || (a.Kind == fact.AskSignIn && a.Status == "dismissed") ||
		(asked && platform.OwnProgram))
	if out.Skipped && platform.OwnProgram {
		out.Status = askTakenBack
	}
	out.Options = askOptions(a.Options)
	for _, st := range a.Steps {
		out.Steps = append(out.Steps, &semperv1.AskStep{Prompt: st.Prompt, Options: askOptions(st.Options), MultiSelect: st.MultiSelect,
			AllowCustom: st.AllowCustom, Answered: st.Answer})
	}
	for _, d := range a.Details {
		if asked && d.Key == normalize.DetailUrgency {
			continue // on the item: not something a yes would do
		}
		// A choice's options and its answer have fields of their own. On an
		// approval, an input can have one of these names: it is shown.
		if a.Kind != fact.AskChoice || (d.Key != "option" && d.Key != "answer") {
			out.Details = append(out.Details, &semperv1.Detail{Key: d.Key, Value: d.Value})
		}
	}
	if !a.Open {
		return out
	}
	out.Risk = riskOf(p, a)
	caps := s.caps(p)
	var acts []string
	if s.opt.Answer != nil {
		acts = caps.Asks[a.Kind]
	}
	can := func(x string) bool { return slices.Contains(acts, x) }
	// Words always go with an ask where the agent takes them (DECISIONS 167):
	// with the ask's no where it has one (CHANGE: this version is turned
	// down), else as a reply beside it (REPLY: it stays open). After the
	// answers, before the hand-off; never past the dev guardrail.
	var handOff []semperv1.AskAction // only a provider with its own app to open
	// An ask from an agent that reports to Semper lives in Semper, not in the
	// agent's own app: nothing there to hand off to, and a typed answer (CUSTOM) is
	// how to answer in words, so a plain reply that would leave it open is
	// not offered (DECISIONS 175).
	reportsToSemper := p == OfficialProvider
	if caps.DeepLinks && !reportsToSemper {
		handOff = []semperv1.AskAction{semperv1.AskAction_ASK_ACTION_HAND_OFF}
	}
	after := func(no bool) []semperv1.AskAction {
		switch {
		case blocked:
			return handOff
		case no && can(provider.AnswerChange):
			return append([]semperv1.AskAction{semperv1.AskAction_ASK_ACTION_CHANGE}, handOff...)
		case caps.AskReplies && !reportsToSemper:
			return append([]semperv1.AskAction{semperv1.AskAction_ASK_ACTION_REPLY}, handOff...)
		}
		return handOff
	}
	add := func(ok bool, x semperv1.AskAction) {
		if ok {
			out.Actions = append(out.Actions, x)
		}
	}
	switch {
	case len(acts) > 0 && blocked:
		out.Actions = handOff
		out.WhyNot = whyBlocked(p)
	case a.Kind == fact.AskChoice && can(provider.AnswerChoose) && pickable(a) && (!many(a) || caps.ChooseMany):
		add(true, semperv1.AskAction_ASK_ACTION_CHOOSE)
		add(can(provider.AnswerSkip), semperv1.AskAction_ASK_ACTION_SKIP)
		add(a.AllowCustom && can(provider.AnswerCustom), semperv1.AskAction_ASK_ACTION_CUSTOM)
		out.Actions = append(out.Actions, after(can(provider.AnswerSkip))...)
	case a.Kind == fact.AskChoice && a.AllowCustom && can(provider.AnswerCustom):
		add(true, semperv1.AskAction_ASK_ACTION_CUSTOM)
		out.Actions = append(out.Actions, after(false)...)
	case a.Kind == fact.AskEmailDraft && a.Resolvable && (can(provider.AnswerSendDraft) || can(provider.AnswerDiscard)):
		// Send only a draft Semper shows whole, exactly as shown.
		add(can(provider.AnswerSendDraft), semperv1.AskAction_ASK_ACTION_SEND_DRAFT)
		add(can(provider.AnswerDiscard), semperv1.AskAction_ASK_ACTION_DISCARD)
		out.Actions = append(out.Actions, after(can(provider.AnswerDiscard))...)
	case typedAction[a.Kind] != "":
		// A sign-in or a secret: fill it in, where what the person types goes
		// straight to the provider with no copy kept; say no
		// to a sign-in, never to a payment card; or answer
		// in words.
		fill := a.Resolvable && a.Form != nil && s.opt.Typed != nil && can(typedAction[a.Kind])
		skip := a.Kind == fact.AskSignIn && can(provider.AnswerSkip) && a.Why != fact.WhyPaymentCard
		add(fill, map[string]semperv1.AskAction{fact.AskSignIn: semperv1.AskAction_ASK_ACTION_SIGN_IN, fact.AskSecret: semperv1.AskAction_ASK_ACTION_GIVE_SECRET}[a.Kind])
		add(skip, semperv1.AskAction_ASK_ACTION_SKIP)
		out.Actions = append(out.Actions, after(skip)...)
		if !fill {
			out.WhyNot = whyNotDefault(p)
			if a.Why == fact.WhyPaymentCard {
				out.WhyNot = "This is a payment card form. Semper never fills in payment details. Answer it in " + appName(p) + "."
			}
		}
	case a.Kind == fact.AskConnect && a.Resolvable && (can(provider.AnswerApprove) || can(provider.AnswerSkip)):
		// Allow is this time only; never "always" (DECISIONS 076).
		add(can(provider.AnswerApprove), semperv1.AskAction_ASK_ACTION_APPROVE)
		add(can(provider.AnswerSkip), semperv1.AskAction_ASK_ACTION_SKIP)
		out.Actions = append(out.Actions, after(can(provider.AnswerSkip))...)
	case a.Kind != fact.AskConnect && a.Kind != fact.AskEmailDraft && typedAction[a.Kind] == "" && a.Resolvable && (can(provider.AnswerApprove) || can(provider.AnswerDeny)):
		add(can(provider.AnswerApprove), semperv1.AskAction_ASK_ACTION_APPROVE)
		add(can(provider.AnswerDeny), semperv1.AskAction_ASK_ACTION_DENY)
		out.Actions = append(out.Actions, after(can(provider.AnswerDeny))...)
	case a.Kind == fact.AskChoice && caps.DeepLinks:
		out.Actions = after(false)
		out.WhyNot = whyNoPick(p, a)
	case asked && !a.Resolvable:
		out.WhyNot = whyNotWhole
	default:
		out.Actions = after(false)
		out.WhyNot = whyNotDefault(p)
	}
	return out
}

func askOptions(opts []fact.Option) []*semperv1.AskOption {
	var out []*semperv1.AskOption
	for _, o := range opts {
		out = append(out, &semperv1.AskOption{Label: o.Label, Value: o.Value, Primary: o.Primary})
	}
	return out
}

// pickable: the choice has options to pick, its own or its steps'.
func pickable(a fact.Ask) bool { return len(a.Options) > 0 || len(a.Steps) > 0 }

// many: answering the choice takes several picks or steps (DECISIONS 097).
func many(a fact.Ask) bool { return a.MultiSelect || len(a.Steps) > 0 }

// picksOf checks a CHOOSE answer against the choice as Semper read it. For a
// choice with several picks or in steps it returns each step as seen, with
// its picks (DECISIONS 097); for a choice of one pick, nothing.
func picksOf(a fact.Ask, m *semperv1.AnswerAskRequest) ([]fact.StepAnswer, error) {
	bad := func(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }
	const none = "pick at least one option, or skip the choice"
	switch {
	case len(a.Steps) > 0:
		if len(m.Values) != 0 || m.Text != "" || len(m.Steps) != len(a.Steps) {
			return nil, bad(fmt.Sprintf("send one answer for each of the %d steps, in steps", len(a.Steps)))
		}
		out := make([]fact.StepAnswer, len(a.Steps))
		picked := false
		for i, st := range a.Steps {
			sa, err := stepPicks(fact.StepAnswer{Key: st.Key, MultiSelect: st.MultiSelect, AllowCustom: st.AllowCustom}, st.Options, m.Steps[i].GetValues(), m.Steps[i].GetText())
			if err != nil {
				return nil, bad(fmt.Sprintf("step %d: %v", i+1, err))
			}
			picked = picked || len(sa.Values) > 0 || sa.Text != ""
			out[i] = sa
		}
		if !picked {
			return nil, bad(none)
		}
		return out, nil
	case a.MultiSelect:
		if len(m.Steps) != 0 {
			return nil, bad("this choice has no steps")
		}
		sa, err := stepPicks(fact.StepAnswer{MultiSelect: true, AllowCustom: a.AllowCustom}, a.Options, m.Values, m.Text)
		switch {
		case err != nil:
			return nil, bad(err.Error())
		case len(sa.Values) == 0 && sa.Text == "":
			return nil, bad(none)
		}
		return []fact.StepAnswer{sa}, nil
	}
	if len(m.Values) != 1 || m.Text != "" || len(m.Steps) != 0 || !slices.ContainsFunc(a.Options, func(o fact.Option) bool { return o.Value == m.Values[0] }) {
		return nil, bad("pick one of the ask's options")
	}
	return nil, nil
}

// stepPicks checks one step's picks: its own options, each once; a typed
// answer only where the step takes one; at most one of either in a step of
// one pick.
func stepPicks(sa fact.StepAnswer, opts []fact.Option, values []string, text string) (fact.StepAnswer, error) {
	for _, o := range opts {
		sa.Options = append(sa.Options, o.Value)
	}
	for _, v := range values {
		if !slices.Contains(sa.Options, v) {
			return sa, errors.New("pick among the step's options")
		}
		if !slices.Contains(sa.Values, v) {
			sa.Values = append(sa.Values, v)
		}
	}
	sa.Text = strings.TrimSpace(text)
	n := len(sa.Values)
	if sa.Text != "" {
		n++
	}
	switch {
	case sa.Text != "" && !sa.AllowCustom:
		return sa, errors.New("this choice takes no typed answer")
	case utf8.RuneCountInString(sa.Text) > maxCustomAnswer:
		return sa, fmt.Errorf("type an answer of at most %d characters", maxCustomAnswer)
	case !sa.MultiSelect && n > 1:
		return sa, errors.New("pick one option, or type an answer")
	}
	return sa, nil
}

var actionState = map[string]semperv1.ActionState{
	engine.ActionQueued: semperv1.ActionState_ACTION_STATE_QUEUED, engine.ActionDelivered: semperv1.ActionState_ACTION_STATE_DELIVERED,
	engine.ActionRejected: semperv1.ActionState_ACTION_STATE_REJECTED, engine.ActionUnknown: semperv1.ActionState_ACTION_STATE_UNKNOWN,
}

var askAction = map[string]semperv1.AskAction{
	provider.AnswerChoose: semperv1.AskAction_ASK_ACTION_CHOOSE, provider.AnswerSkip: semperv1.AskAction_ASK_ACTION_SKIP,
	provider.AnswerCustom: semperv1.AskAction_ASK_ACTION_CUSTOM, provider.AnswerApprove: semperv1.AskAction_ASK_ACTION_APPROVE,
	provider.AnswerDeny: semperv1.AskAction_ASK_ACTION_DENY, provider.AnswerSendDraft: semperv1.AskAction_ASK_ACTION_SEND_DRAFT,
	provider.AnswerDiscard: semperv1.AskAction_ASK_ACTION_DISCARD, provider.AnswerSignIn: semperv1.AskAction_ASK_ACTION_SIGN_IN,
	provider.AnswerGiveSecret: semperv1.AskAction_ASK_ACTION_GIVE_SECRET, provider.AnswerChange: semperv1.AskAction_ASK_ACTION_CHANGE,
}

// writes are the actions that answer through the provider.
var writes = map[semperv1.AskAction]string{
	semperv1.AskAction_ASK_ACTION_CHOOSE: provider.AnswerChoose, semperv1.AskAction_ASK_ACTION_SKIP: provider.AnswerSkip,
	semperv1.AskAction_ASK_ACTION_CUSTOM: provider.AnswerCustom, semperv1.AskAction_ASK_ACTION_APPROVE: provider.AnswerApprove,
	semperv1.AskAction_ASK_ACTION_DENY: provider.AnswerDeny, semperv1.AskAction_ASK_ACTION_SEND_DRAFT: provider.AnswerSendDraft,
	semperv1.AskAction_ASK_ACTION_DISCARD: provider.AnswerDiscard, semperv1.AskAction_ASK_ACTION_SIGN_IN: provider.AnswerSignIn,
	semperv1.AskAction_ASK_ACTION_GIVE_SECRET: provider.AnswerGiveSecret, semperv1.AskAction_ASK_ACTION_CHANGE: provider.AnswerChange,
}

var verbOf = map[string]semperv1.Verb{
	"": semperv1.Verb_VERB_ANSWER, engine.VerbAnswer: semperv1.Verb_VERB_ANSWER, engine.CommandStop: semperv1.Verb_VERB_STOP,
	engine.CommandRate: semperv1.Verb_VERB_RATE, engine.CommandRoutine: semperv1.Verb_VERB_ROUTINE,
}

// maxCustomAnswer is the longest typed answer, in characters.
const maxCustomAnswer = 4000

// maxTypedValue is the longest value typed into a form field, in characters.
const maxTypedValue = 2000

// typedValues checks what a person typed into a sign-in or a secret against
// the form Semper showed: every value for one of its fields,
// each field once, every required field filled in, a secret's one value. It
// returns the values that are not empty, by field id, and those ids, sorted.
// No error repeats a value.
func typedValues(a fact.Ask, action string, m *semperv1.AnswerAskRequest) (map[string]string, []string, error) {
	bad := func(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }
	switch {
	case a.Form == nil:
		return nil, nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("this ask has no form to fill in"))
	case typedAction[a.Kind] != action:
		return nil, nil, bad(fmt.Sprintf("this ask does not take %s", action))
	case len(m.Values) != 0 || m.Text != "" || len(m.Steps) != 0:
		return nil, nil, bad("put what you typed in form_values only")
	case m.SaveInProvider && (action != provider.AnswerSignIn || !a.Form.SaveAvailable):
		return nil, nil, bad("this form cannot be saved in the provider")
	case len(m.FormValues) > len(a.Form.Fields):
		return nil, nil, bad("more values than the form has fields")
	}
	byID := map[string]fact.FormField{}
	for _, f := range a.Form.Fields {
		byID[f.ID] = f
	}
	out := map[string]string{}
	seen := map[string]bool{}
	for _, v := range m.FormValues {
		f, ok := byID[v.GetFieldId()]
		switch {
		case !ok:
			clear(out)
			return nil, nil, bad("a value for a field this form does not have")
		case seen[f.ID]:
			clear(out)
			return nil, nil, bad("a value for the field " + fieldName(f) + " twice")
		case utf8.RuneCountInString(v.GetValue()) > maxTypedValue:
			clear(out)
			return nil, nil, bad(fmt.Sprintf("%s is longer than %d characters", fieldName(f), maxTypedValue))
		case f.Type == "checkbox" && v.GetValue() != "true" && v.GetValue() != "false" && v.GetValue() != "":
			clear(out)
			return nil, nil, bad("tick " + fieldName(f) + " or leave it")
		case f.Type == "select" && v.GetValue() != "" && !slices.ContainsFunc(f.Options, func(o fact.Option) bool { return o.Value == v.GetValue() }):
			clear(out)
			return nil, nil, bad("pick one of the options for " + fieldName(f))
		}
		seen[f.ID] = true
		// An unticked checkbox sends nothing: only fields with a value go.
		if v.GetValue() != "" && !(f.Type == "checkbox" && v.GetValue() == "false") {
			out[f.ID] = v.GetValue()
		}
	}
	for _, f := range a.Form.Fields {
		if f.Required && strings.TrimSpace(out[f.ID]) == "" {
			clear(out)
			return nil, nil, bad("fill in " + fieldName(f))
		}
	}
	if len(out) == 0 {
		return nil, nil, bad("type something to send")
	}
	ids := make([]string, 0, len(out))
	for id := range out {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return out, ids, nil
}

// fieldName names a field in an error: its label, never a value.
func fieldName(f fact.FormField) string {
	if f.Label != "" {
		return f.Label
	}
	return "the field " + f.ID
}

func toActionStatus(a engine.ActionRow) *semperv1.ActionStatus {
	out := &semperv1.ActionStatus{ClientRequestId: a.ClientRequestID, InterruptId: a.InterruptID, BotKey: BotKey(a.Provider, a.BotID),
		State: actionState[a.State], Error: refusalWords(a.Provider, a.Error), Verb: verbOf[a.Verb], RunId: a.RunID, RoutineId: a.RoutineID, Note: a.Note,
		Client: clientOfWords[a.Client], DeviceId: a.DeviceID}
	if a.Verb == engine.CommandRoutine {
		out.RoutineAction = routineAction[a.Action]
	} else {
		out.Action = askAction[a.Action]
	}
	return out
}

// statusOfRow is an action's state from its outbox row: an answer or a verb.
func statusOfRow(r engine.OutboxRow) *semperv1.ActionStatus {
	row := engine.ActionRow{ClientRequestID: r.ClientRequestID, Provider: r.Provider, BotID: r.BotID, Error: r.LastError, Note: r.Note}
	switch r.Kind {
	case engine.OutboxAction:
		var b engine.ActionBody
		_ = json.Unmarshal(r.Body, &b)
		row.Verb, row.RunID, row.RoutineID, row.Action = b.Verb, b.RunID, b.RoutineID, b.Action
	default:
		var b engine.AnswerBody
		_ = json.Unmarshal(r.Body, &b)
		row.Verb, row.InterruptID, row.Action = engine.VerbAnswer, b.InterruptID, b.Action
		row.Client, row.DeviceID = b.Client, b.DeviceID
	}
	row.State = engine.ActionQueued
	switch {
	case r.Result == engine.SendAccepted:
		row.State = engine.ActionDelivered
	case r.Result == engine.SendRejected:
		row.State = engine.ActionRejected
	case r.Result == engine.SendUnknown:
		row.State = engine.ActionUnknown
	}
	return toActionStatus(row)
}

// blocked reports whether the dev guardrail refuses writes to an agent.
func (s *Service) blocked(p provider.ID, botID string) bool {
	return s.opt.SendAllowed != nil && s.opt.SendAllowed(p, botID) != nil
}

// interrupt converts an interrupt with its ask and the answer in flight.
func (s *Service) interrupt(ctx context.Context, q engine.Queryer, in engine.InterruptRow) *semperv1.Interrupt {
	out := toInterrupt(in)
	out.ChatId = chatOfRun(ctx, q, in.RunID)
	if in.Kind == engine.KindApproval && in.ApprovalEntryID != "" {
		if m, ok, err := engine.MessageByEntry(ctx, q, in.Provider, in.BotID, in.ApprovalEntryID); err == nil && ok {
			hash, _ := engine.LatestRawHash(ctx, q, in.Provider, in.BotID, in.ApprovalEntryID)
			out.Ask = s.askOf(in.Provider, m.Approval, in.ApprovalEntryID, hash, s.blocked(in.Provider, in.BotID))
			s.answeredBy(ctx, q, out.Ask, in.ID)
		}
	}
	if in.State == engine.IntResolving {
		if r, ok, err := engine.LatestAnswer(ctx, q, in.ID); err == nil && ok {
			out.Pending = statusOfRow(r)
		}
	}
	return out
}

// message converts a message, with its ask when it is one.
func (s *Service) message(ctx context.Context, q engine.Queryer, m engine.MessageRow) *semperv1.Message {
	out := toMessage(m)
	out.Attachments = s.attachmentsOf(m.Attachments)
	if len(m.Approval) > 0 {
		hash, _ := engine.LatestRawHash(ctx, q, m.Provider, m.BotID, m.EntryID)
		out.Ask = s.askOf(m.Provider, m.Approval, m.EntryID, hash, s.blocked(m.Provider, m.BotID))
		s.answeredBy(ctx, q, out.Ask, engine.AskInterruptID(m.Provider, m.BotID, m.EntryID))
	}
	return out
}

// answeredBy says when and from where the person answered an ask from
// Semper, when they did (DECISIONS 207). An ask answered elsewhere, or by
// the platform on its own, gets none: Semper never says "you" for those.
func (s *Service) answeredBy(ctx context.Context, q engine.Queryer, a *semperv1.Ask, interruptID string) {
	if a == nil {
		return
	}
	r, ok, err := engine.AnswerOf(ctx, q, interruptID)
	if err != nil || !ok || r.Command.EntryID != a.EntryId {
		return
	}
	by := &semperv1.AskAnsweredBy{At: ts(r.At), Client: clientOfWords[r.Command.Client], Action: askAction[r.Command.Action],
		State: semperv1.ActionState_ACTION_STATE_QUEUED}
	if o := r.Outcome; o != nil {
		by.State = map[string]semperv1.ActionState{engine.SendAccepted: semperv1.ActionState_ACTION_STATE_DELIVERED,
			engine.SendRejected: semperv1.ActionState_ACTION_STATE_REJECTED, engine.SendUnknown: semperv1.ActionState_ACTION_STATE_UNKNOWN}[o.Result]
		if o.Gone { // the provider no longer had the ask: its words, on the closed ask (DECISIONS 286)
			by.Gone = o.Error
		}
	}
	a.AnsweredBy = by
}

// AnswerAsk records one answer to an ask: an option, or skip. It answers once
// the answer is recorded; delivery shows up as action.* events, and the next
// read of the agent confirms it. Every answer is a person's click: nothing
// here is ever sent on its own.
func (s *Service) AnswerAsk(ctx context.Context, req *connect.Request[semperv1.AnswerAskRequest]) (*connect.Response[semperv1.AnswerAskResponse], error) {
	res, err := s.answer(ctx, req.Msg, "")
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(res), nil
}

// What an answer that comes too late is told.
const (
	alreadyAnswering = "An answer to this ask is already on its way."
	noLongerOpen     = "This ask is no longer open."
)

// answer checks one answer and records it; together ties it to the others
// given with it (DECISIONS 206).
func (s *Service) answer(ctx context.Context, m *semperv1.AnswerAskRequest, together string) (*semperv1.AnswerAskResponse, error) {
	q := steady{s.opt.Reader}
	failed := func(msg string) error { return connect.NewError(connect.CodeFailedPrecondition, errors.New(msg)) }

	action, ok := writes[m.Action]
	if !ok {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("answer with one of the ask's actions"))
	}
	if !provider.Typed(action) && (len(m.FormValues) > 0 || m.SaveInProvider) {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("form_values and save_in_provider go only with SIGN_IN or GIVE_SECRET"))
	}
	if m.Draft != nil && action != provider.AnswerSendDraft {
		return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("an edited draft goes only with SEND_DRAFT"))
	}
	if len(m.ClientRequestId) > maxClientRequestID {
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("client_request_id is longer than %d", maxClientRequestID))
	}
	caller := devices.CallerFrom(ctx)
	if err := deviceAnswerShape(caller, m, action); err != nil {
		return nil, err
	}
	in, ok, err := engine.InterruptByID(ctx, q, m.InterruptId)
	switch {
	case err != nil:
		return nil, internal("ask", err)
	case !ok || in.Kind != engine.KindApproval || in.ApprovalEntryID == "":
		return nil, connect.NewError(connect.CodeNotFound, fmt.Errorf("no ask %s", m.InterruptId))
	}
	if m.ClientRequestId != "" { // the same request again: the first result
		if r, ok, err := engine.LatestAnswer(ctx, q, in.ID); err == nil && ok && r.ClientRequestID == m.ClientRequestId {
			return &semperv1.AnswerAskResponse{Interrupt: s.interrupt(ctx, q, in), Status: statusOfRow(r)}, nil
		}
	}
	switch in.State {
	case engine.IntResolving:
		return nil, failed(alreadyAnswering)
	case engine.IntOpen, engine.IntSnoozed:
	default:
		return nil, failed(noLongerOpen)
	}
	msg, ok, err := engine.MessageByEntry(ctx, q, in.Provider, in.BotID, in.ApprovalEntryID)
	if err != nil || !ok {
		return nil, internal("ask message", fmt.Errorf("entry %s: %v", in.ApprovalEntryID, err))
	}
	hash, err := engine.LatestRawHash(ctx, q, in.Provider, in.BotID, in.ApprovalEntryID)
	if err != nil {
		return nil, internal("ask version", err)
	}
	ask := s.askOf(in.Provider, msg.Approval, in.ApprovalEntryID, hash, false) // the guardrail answers below, in its own words
	parsed, _ := parseAsk(msg.Approval)
	if ask == nil {
		return nil, failed(whyNotDefault(in.Provider))
	}
	if !slices.Contains(ask.Actions, m.Action) {
		for _, a := range ask.Actions {
			if _, w := writes[a]; w { // the ask takes answers, just not this one
				return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("this ask does not take %s", action))
			}
		}
		why := ask.WhyNot
		if why == "" {
			why = whyNotDefault(in.Provider)
		}
		return nil, failed(why)
	}
	if m.EntryHash != "" && m.EntryHash != hash {
		return nil, failed("This ask changed since you saw it. Look at it again, then answer.")
	}
	var draft json.RawMessage
	var platform string
	var signature *string
	if action == provider.AnswerSendDraft {
		// Send exactly the draft the person saw: its version is required.
		if m.EntryHash == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("send the draft's entry_hash: Semper sends only the version you saw"))
		}
		if parsed.Draft == nil || !parsed.Draft.Whole || len(parsed.Draft.Raw) == 0 {
			return nil, failed(whyNotDefault(in.Provider))
		}
		draft, platform = parsed.Draft.Raw, parsed.Draft.Platform
		switch {
		case platform == "email":
			// The email as shown, or as you edited it, and the signature it
			// showed under the body.
			if draft, err = emailToSend(appName(in.Provider), parsed.Draft, m.Draft); err != nil {
				return nil, err
			}
			shown := parsed.Draft.SignatureHTML
			signature = &shown
		case m.Draft != nil:
			return nil, invalid("Semper edits email drafts only.")
		}
	}
	var typed map[string]string
	var fields []string
	if provider.Typed(action) {
		// Only the version the person saw, and only what its form asks for.
		if m.EntryHash == "" {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("send the ask's entry_hash: Semper sends only to the form you saw"))
		}
		if typed, fields, err = typedValues(parsed, action, m); err != nil {
			return nil, err
		}
	}
	var steps []fact.StepAnswer
	values, text := m.Values, strings.TrimSpace(m.Text)
	switch action {
	case provider.AnswerChoose:
		if steps, err = picksOf(parsed, m); err != nil {
			return nil, err
		}
		if len(steps) == 1 { // a multi-select choice: its picks, each once, and the typed answer
			values, text = steps[0].Values, steps[0].Text
		}
	case provider.AnswerCustom:
		if n := utf8.RuneCountInString(strings.TrimSpace(m.Text)); n == 0 || n > maxCustomAnswer || len(m.Values) != 0 || len(m.Steps) != 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("type an answer of 1 to %d characters", maxCustomAnswer))
		}
	case provider.AnswerChange:
		if n := utf8.RuneCountInString(text); n == 0 || n > maxCustomAnswer || len(m.Values) != 0 || len(m.Steps) != 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("say what to change, in 1 to %d characters", maxCustomAnswer))
		}
	case provider.AnswerSignIn, provider.AnswerGiveSecret: // checked above
	default:
		if len(m.Values) != 0 || m.Text != "" || len(m.Steps) != 0 {
			return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("%s takes no value", action))
		}
	}
	if s.opt.SendAllowed != nil {
		if err := s.opt.SendAllowed(in.Provider, in.BotID); err != nil {
			return nil, connect.NewError(connect.CodePermissionDenied, err)
		}
	}
	// Last, so a signed request id is spent only on an answer that goes.
	sig, err := s.deviceSigned(caller, m)
	if err != nil {
		return nil, err
	}
	nonce, err := newNonce()
	if err != nil {
		return nil, internal("nonce", err)
	}
	if typed != nil {
		// The values wait in memory for the outbox's one call, under its
		// nonce. The command records only which fields.
		s.opt.Typed.Put(nonce, typed)
		clear(typed)
	}
	cmd := engine.CommandInput{Kind: engine.CommandAnswer, Nonce: nonce,
		ClientRequestID: m.ClientRequestId, InterruptID: in.ID, EntryID: in.ApprovalEntryID, AskKind: ask.Kind, Action: action, Values: values,
		Steps: steps, Text: text, RunID: parsed.RunID, RequestID: parsed.RequestID, Generation: parsed.Generation,
		Draft: draft, Platform: platform, ShownSignature: signature, Fields: fields, SaveInProvider: m.SaveInProvider,
		Client: clientOf(ctx, m.Client), Shown: ask.Prompt, TogetherID: together}
	stamp(ctx, &cmd)
	cmd.DeviceSignature = sig
	row, err := s.opt.Answer.Send(ctx, in.Provider, in.BotID, cmd)
	if fields != nil && (err != nil || row.Nonce != nonce) {
		s.opt.Typed.Drop(nonce) // not queued, or an earlier request's row: these values go nowhere
	}
	switch {
	case errors.Is(err, engine.ErrAnswering): // another answer, or the ask's own end, came first
		return nil, failed(alreadyAnswering)
	case errors.Is(err, engine.ErrAskOver):
		return nil, failed(noLongerOpen)
	case err != nil:
		return nil, internal("queue the answer", err)
	}
	now, ok, err := engine.InterruptByID(ctx, q, in.ID)
	if err != nil || !ok {
		return nil, internal("ask", fmt.Errorf("re-read %s: %v", in.ID, err))
	}
	return &semperv1.AnswerAskResponse{Interrupt: s.interrupt(ctx, q, now), Status: statusOfRow(row)}, nil
}
