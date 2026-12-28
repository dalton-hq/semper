package daemon

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/durationpb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/api"
	"github.com/dalton-hq/semper/internal/provider/claude/claudemock"
	"github.com/dalton-hq/semper/internal/provider/hermes/hermesmock"
)

// Seed makes what a person would have made in Semper before a demo starts
// (a deadline, a saved group, a star). It goes
// through the API like the app, so every rule applies, and the inputs it
// records are commands at the time it runs: nothing is back-dated and the
// reducer stays pure. Only --provider mock sets one.
type Seed func(ctx context.Context, svc *api.Service) error

// seedWait is how long a seed waits for the agents it needs to be read.
const seedWait = 30 * time.Second

// The seeds' names, shared with the launch tools (tools/launch).
const (
	DemoDutyID     = "weekly-digest"
	DemoGroupName  = "Launch team"
	BotsGroupName  = "Lisbon week"
	demoGroupNote  = "You are working on the v2 launch. Answer in one paragraph."
	demoDutyName   = "Weekly support digest"
	demoDutyBotKey = "claude:" + claudemock.DemoSupport
)

// DemoSeed is the demo's Semper side, as plain Vite shows it (web/src/demo):
// a deadline on Claude's support agent, whose weekly digest someone paused,
// due a minute or two after the start so it is missed while you watch (a
// deadline counts only windows that open after it is made, ARCHITECTURE 8.4);
// the saved group Launch team, with one agent on each of three platforms; and
// studio starred. now is read once, to place the deadline; loc is the
// person's time zone.
func DemoSeed(now func() time.Time, loc *time.Location) Seed {
	return func(ctx context.Context, svc *api.Service) error {
		keys := map[string]string{"support": demoDutyBotKey, "planner": "claude-duet:planner", "studio": "meta-muse:studio", "travel": "openai-dots:travel"}
		if err := waitForBots(ctx, svc, keys); err != nil {
			return err
		}
		// The window opens at least 30 s from now and lasts the shortest
		// lookback, a minute, with no grace: missed in 1.5 to 2.5 min.
		due := now().In(loc).Add(90 * time.Second).Truncate(time.Minute).Add(time.Minute)
		if _, err := svc.UpsertDuty(ctx, connect.NewRequest(&semperv1.UpsertDutyRequest{Duty: &semperv1.Duty{
			Id: DemoDutyID, BotKey: keys["support"], Name: demoDutyName,
			Schedule: fmt.Sprintf("%d %d * * *", due.Minute(), due.Hour()), TimeZone: loc.String(),
			Grace: durationpb.New(0), Lookback: durationpb.New(time.Minute), Expect: semperv1.DutyExpect_DUTY_EXPECT_RECEIPT_OK,
		}})); err != nil {
			return fmt.Errorf("seed the deadline: %w", err)
		}
		if _, err := svc.SaveGroup(ctx, connect.NewRequest(&semperv1.SaveGroupRequest{
			Name: DemoGroupName, MemberBotKeys: []string{keys["planner"], keys["studio"], keys["travel"]}, Note: demoGroupNote,
		})); err != nil {
			return fmt.Errorf("seed the saved group: %w", err)
		}
		if _, err := svc.SetFavorite(ctx, connect.NewRequest(&semperv1.SetFavoriteRequest{BotKey: keys["studio"], Starred: true})); err != nil {
			return fmt.Errorf("seed the star: %w", err)
		}
		return nil
	}
}

// BotsSeed is --scenario bots' Semper side (DECISIONS 304, 405): the Lisbon
// week group, with two Grok Bot agents and a Hermes one, planner starred, and
// a message to mailroom, the fake Hermes's second profile, which works on it
// while you look around.
func BotsSeed() Seed {
	return func(ctx context.Context, svc *api.Service) error {
		keys := map[string]string{"planner": "grokbot-official:planner", "travel": "grokbot-official:travel", "mailroom": "hermes:" + hermesmock.BotsProfile}
		if err := waitForBots(ctx, svc, keys); err != nil {
			return err
		}
		if _, err := svc.SaveGroup(ctx, connect.NewRequest(&semperv1.SaveGroupRequest{
			Name: BotsGroupName, MemberBotKeys: []string{keys["planner"], keys["travel"], keys["mailroom"]}, Note: "I am in Lisbon from Monday to Friday. Answer in one line.",
		})); err != nil {
			return fmt.Errorf("seed the saved group: %w", err)
		}
		if _, err := svc.SetFavorite(ctx, connect.NewRequest(&semperv1.SetFavoriteRequest{BotKey: keys["planner"], Starred: true})); err != nil {
			return fmt.Errorf("seed the star: %w", err)
		}
		if _, err := svc.SendPrompt(ctx, connect.NewRequest(&semperv1.SendPromptRequest{BotKey: keys["mailroom"], Text: hermesmock.BotsWork, ClientRequestId: "demo-mailroom"})); err != nil {
			return fmt.Errorf("seed mailroom's work: %w", err)
		}
		return nil
	}
}

// waitForBots waits until the snapshot has every agent named.
func waitForBots(ctx context.Context, svc *api.Service, keys map[string]string) error {
	ctx, cancel := context.WithTimeout(ctx, seedWait)
	defer cancel()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		snap, err := svc.GetSnapshot(ctx, connect.NewRequest(&semperv1.GetSnapshotRequest{}))
		if err == nil {
			have := map[string]bool{}
			for _, b := range snap.Msg.Bots {
				have[b.BotKey] = true
			}
			all := true
			for _, k := range keys {
				all = all && have[k]
			}
			if all {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return errors.New("the demo's agents were not read in time")
		case <-t.C:
		}
	}
}
