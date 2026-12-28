package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	connectrpc "connectrpc.com/connect"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/durationpb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/gen/semper/v1/semperv1connect"
	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/daemon"
	"github.com/dalton-hq/semper/internal/duty"
)

// semper duty manages deadlines through the running daemon's control socket
// (DECISIONS 064): the daemon checks them exactly as it does for the app.

func newDutyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "duty",
		Short: "List, add, change and delete deadlines",
		Long: "A deadline says an agent should report back by a time, on a schedule. Semper tells you when one is missed. " +
			"These commands talk to the running Semper (semper serve).",
	}
	cmd.AddCommand(newDutyListCmd(), newDutyAddCmd(), newDutyEditCmd(), newDutyRmCmd())
	return cmd
}

// dutyFlags are the flags add and edit share.
type dutyFlags struct {
	agent, name, id, schedule, daily, weekdays, weekly, tz, counts string
	grace, lookback                                                time.Duration
	pause, resume                                                  bool
}

func (f *dutyFlags) register(cmd *cobra.Command, add bool) {
	fs := cmd.Flags()
	if add {
		fs.StringVar(&f.agent, "agent", "", "the agent's id, like hermes:hermes-agent")
		fs.StringVar(&f.id, "id", "", "the deadline's id: lower-case letters, digits and dashes (default: made from the name)")
	}
	fs.StringVar(&f.name, "name", "", "what the agent should have done, in a few words")
	fs.StringVar(&f.schedule, "schedule", "", `a 5-field cron, such as "0 10 * * *"`)
	fs.StringVar(&f.daily, "daily", "", "every day by HH:MM")
	fs.StringVar(&f.weekdays, "weekdays", "", "Monday to Friday by HH:MM")
	fs.StringVar(&f.weekly, "weekly", "", `once a week, such as "fri 17:00"`)
	fs.StringVar(&f.tz, "tz", "", "the time zone, such as Europe/London (default: this computer's)")
	fs.DurationVar(&f.grace, "grace", duty.DefaultGrace, "how long after the due time it still counts")
	fs.DurationVar(&f.lookback, "lookback", duty.DefaultLookback, "how long before the due time a report counts")
	fs.StringVar(&f.counts, "counts", "report", "what counts: report (a report that names the deadline) or any (any message)")
	if !add {
		fs.BoolVar(&f.pause, "pause", false, "stop counting until you resume it")
		fs.BoolVar(&f.resume, "resume", false, "count again, from the next window")
	}
}

func newDutyListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List deadlines with their record and next due time",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			res, err := c.ListDuties(cmd.Context(), connectrpc.NewRequest(&semperv1.ListDutiesRequest{}))
			if err != nil {
				return fromDaemon(err)
			}
			out := cmd.OutOrStdout()
			if len(res.Msg.Duties) == 0 {
				fmt.Fprintln(out, "No deadlines yet. Add one with semper duty add.")
				return nil
			}
			for i, d := range res.Msg.Duties {
				if i > 0 {
					fmt.Fprintln(out)
				}
				printDuty(out, d)
			}
			return nil
		},
	}
}

func newDutyAddCmd() *cobra.Command {
	var f dutyFlags
	cmd := &cobra.Command{
		Use:   "add --agent ID --name NAME (--daily HH:MM | --weekdays HH:MM | --weekly \"DAY HH:MM\" | --schedule CRON)",
		Short: "Add a deadline for an agent",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			if f.agent == "" {
				return plain("Say which agent with --agent, like hermes:hermes-agent.")
			}
			if strings.TrimSpace(f.name) == "" {
				return plain("Give the deadline a name with --name.")
			}
			sched, err := scheduleFlag(f)
			if err != nil {
				return err
			}
			if sched == "" {
				return plain(`Say when it is due: --daily 10:00, --weekdays 10:00, --weekly "fri 17:00" or --schedule "0 10 * * *".`)
			}
			expect, err := countsFlag(f.counts)
			if err != nil {
				return err
			}
			id := f.id
			if id == "" {
				if id = duty.Slug(f.name); id == "" {
					return plain("Give the deadline an id with --id: lower-case letters, digits and dashes.")
				}
			}
			tz, err := zoneFlag(f.tz, d)
			if err != nil {
				return err
			}
			key, err := botKey(f.agent)
			if err != nil {
				return err
			}
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			res, err := c.UpsertDuty(cmd.Context(), connectrpc.NewRequest(&semperv1.UpsertDutyRequest{CreateOnly: true, Duty: &semperv1.Duty{
				Id: id, BotKey: key, Name: f.name, Schedule: sched, TimeZone: tz, Grace: durationpb.New(f.grace),
				Lookback: durationpb.New(f.lookback), Expect: expect,
			}}))
			if err != nil {
				return fromDaemon(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Added the deadline %s.%s\n", res.Msg.Duty.Id, nextDue(res.Msg.Duty))
			return nil
		},
	}
	f.register(cmd, true)
	return cmd
}

func newDutyEditCmd() *cobra.Command {
	var f dutyFlags
	cmd := &cobra.Command{
		Use:   "edit ID [flags]",
		Short: "Change a deadline: only the flags you give change",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if f.pause && f.resume {
				return plain("Use --pause or --resume, not both.")
			}
			sched, err := scheduleFlag(f)
			if err != nil {
				return err
			}
			changed := cmd.Flags().Changed
			var expect semperv1.DutyExpect
			if changed("counts") {
				if expect, err = countsFlag(f.counts); err != nil {
					return err
				}
			}
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			cur, err := findDuty(cmd.Context(), c, args[0])
			if err != nil {
				return err
			}
			if changed("name") {
				cur.Name = f.name
			}
			if sched != "" {
				cur.Schedule = sched
			}
			if changed("tz") {
				cur.TimeZone = f.tz
			}
			if changed("grace") {
				cur.Grace = durationpb.New(f.grace)
			}
			if changed("lookback") {
				cur.Lookback = durationpb.New(f.lookback)
			}
			if changed("counts") {
				cur.Expect = expect
			}
			if f.pause || f.resume {
				cur.Paused = f.pause
			}
			cur.RecentWindows, cur.NextDue = nil, nil
			res, err := c.UpsertDuty(cmd.Context(), connectrpc.NewRequest(&semperv1.UpsertDutyRequest{Duty: cur}))
			if err != nil {
				return fromDaemon(err)
			}
			out := cmd.OutOrStdout()
			switch {
			case f.pause:
				fmt.Fprintf(out, "Paused the deadline %s. It counts nothing until you resume it.\n", cur.Id)
			case f.resume:
				fmt.Fprintf(out, "Resumed the deadline %s.%s\n", cur.Id, nextDue(res.Msg.Duty))
			default:
				fmt.Fprintf(out, "Saved the deadline %s.%s\n", cur.Id, nextDue(res.Msg.Duty))
			}
			return nil
		},
	}
	f.register(cmd, false)
	return cmd
}

func newDutyRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm ID",
		Short: "Delete a deadline and its record",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := dutyClient(cmd)
			if err != nil {
				return err
			}
			if _, err := c.DeleteDuty(cmd.Context(), connectrpc.NewRequest(&semperv1.DeleteDutyRequest{DutyId: args[0]})); err != nil {
				return fromDaemon(err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Deleted the deadline %s.\n", args[0])
			return nil
		},
	}
}

func dutyClient(cmd *cobra.Command) (semperv1connect.SemperServiceClient, error) {
	timeout := depsFrom(cmd.Context()).socketTimeout
	if timeout == 0 {
		timeout = daemon.CallTimeout
	}
	return socketClient(cmd, timeout)
}

// socketClient reaches the running daemon's control socket. Each call may
// take up to timeout; zero means no limit of the client's own.
func socketClient(cmd *cobra.Command, timeout time.Duration) (semperv1connect.SemperServiceClient, error) {
	d := depsFrom(cmd.Context())
	home := config.ResolveHome(d.Getenv, d.UserHome)
	c, err := daemon.SocketClientFor(filepath.Join(home, "semper.sock"), timeout)
	if errors.Is(err, daemon.ErrNotRunning) {
		return nil, plain("Semper is not running. Start it with semper serve.")
	}
	return c, err
}

// fromDaemon passes the daemon's refusal on as it is: one plain sentence.
func fromDaemon(err error) error {
	var ce *connectrpc.Error
	if errors.As(err, &ce) && ce.Code() != connectrpc.CodeInternal && ce.Code() != connectrpc.CodeUnknown && ce.Message() != "" {
		return plain(ce.Message())
	}
	return fmt.Errorf("ask Semper: %w", err)
}

func findDuty(ctx context.Context, c semperv1connect.SemperServiceClient, id string) (*semperv1.Duty, error) {
	res, err := c.ListDuties(ctx, connectrpc.NewRequest(&semperv1.ListDutiesRequest{}))
	if err != nil {
		return nil, fromDaemon(err)
	}
	for _, d := range res.Msg.Duties {
		if d.Id == id {
			return d, nil
		}
	}
	return nil, plain("There is no deadline with the id " + id + ".")
}

// scheduleFlag turns the schedule flags into one cron, empty when none is set.
func scheduleFlag(f dutyFlags) (string, error) {
	set := 0
	for _, v := range []string{f.schedule, f.daily, f.weekdays, f.weekly} {
		if v != "" {
			set++
		}
	}
	switch {
	case set > 1:
		return "", plain("Pick one schedule: --schedule, --daily, --weekdays or --weekly.")
	case f.schedule != "":
		return f.schedule, nil
	}
	return preset(f.daily, f.weekdays, f.weekly)
}

// preset is the cron for the presets of DESIGN 7.6: every day at, weekdays
// at, every week on.
func preset(daily, weekdays, weekly string) (string, error) {
	switch {
	case daily != "":
		h, m, err := clock(daily)
		return fmt.Sprintf("%d %d * * *", m, h), err
	case weekdays != "":
		h, m, err := clock(weekdays)
		return fmt.Sprintf("%d %d * * 1-5", m, h), err
	case weekly != "":
		day, at, _ := strings.Cut(strings.TrimSpace(weekly), " ")
		d, ok := weekday(day)
		if !ok {
			return "", plain(`Start --weekly with a day, such as "fri 17:00".`)
		}
		h, m, err := clock(strings.TrimSpace(at))
		return fmt.Sprintf("%d %d * * %d", m, h, d), err
	}
	return "", nil
}

func clock(text string) (int, int, error) {
	hs, ms, ok := strings.Cut(text, ":")
	h, errH := strconv.Atoi(hs)
	m, errM := strconv.Atoi(ms)
	if !ok || errH != nil || errM != nil || h < 0 || h > 23 || m < 0 || m > 59 || len(ms) != 2 {
		return 0, 0, plain(fmt.Sprintf("Write the time as HH:MM, such as 09:30, not %q.", text))
	}
	return h, m, nil
}

var weekdays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}

func weekday(text string) (int, bool) {
	t := strings.ToLower(text)
	for i, d := range weekdays {
		if len(t) >= 3 && strings.HasPrefix(d, t) {
			return i, true
		}
	}
	return 0, false
}

func countsFlag(v string) (semperv1.DutyExpect, error) {
	switch v {
	case "report":
		return semperv1.DutyExpect_DUTY_EXPECT_RECEIPT_OK, nil
	case "any":
		return semperv1.DutyExpect_DUTY_EXPECT_ANY_ACTIVITY, nil
	}
	return 0, plain("Use --counts report or --counts any.")
}

func zoneFlag(tz string, d Deps) (string, error) {
	if tz != "" {
		return tz, nil
	}
	if z := localZone(d.Getenv, os.Readlink); z != "" {
		return z, nil
	}
	return "", plain("Semper could not tell this computer's time zone: pass --tz, such as --tz Europe/London.")
}

// localZone is this computer's IANA time zone: TZ, or where /etc/localtime
// points. Empty when neither names a zone Semper knows.
func localZone(getenv func(string) string, readlink func(string) (string, error)) string {
	known := func(name string) string {
		if _, err := duty.LoadZone(name); err != nil {
			return ""
		}
		return name
	}
	if tz := strings.TrimPrefix(getenv("TZ"), ":"); tz != "" {
		return known(tz)
	}
	target, err := readlink("/etc/localtime")
	if err != nil {
		return ""
	}
	if _, name, ok := strings.Cut(target, "zoneinfo/"); ok {
		return known(name)
	}
	return ""
}

func printDuty(out io.Writer, d *semperv1.Duty) {
	fmt.Fprintf(out, "%s: %s (%s)\n", d.Id, d.Name, d.BotKey)
	when := d.Schedule
	if s, err := duty.Parse(d.Schedule); err == nil && s.Describe() != "" {
		when = s.Describe()
	}
	counts := "a report that names it counts"
	if d.Expect == semperv1.DutyExpect_DUTY_EXPECT_ANY_ACTIVITY {
		counts = "any message counts"
	}
	fmt.Fprintf(out, "  %s, %s, grace %s, lookback %s: %s.\n", when, d.TimeZone, short(d.Grace.AsDuration()), short(d.Lookback.AsDuration()), counts)
	onTime, total := 0, 0
	for _, w := range d.RecentWindows {
		switch w.State {
		case semperv1.DutyWindowState_DUTY_WINDOW_STATE_MET, semperv1.DutyWindowState_DUTY_WINDOW_STATE_WAIVED:
			onTime++
			total++
		case semperv1.DutyWindowState_DUTY_WINDOW_STATE_MISSED:
			total++
		}
	}
	record := "Not decided yet."
	if total > 0 {
		record = fmt.Sprintf("%d of %d on time.", onTime, total)
	}
	if d.Paused {
		fmt.Fprintf(out, "  %s Paused.\n", record)
		return
	}
	fmt.Fprintf(out, "  %s%s\n", record, nextDue(d))
}

// nextDue is " Next due Sat 14 Nov 10:00." in the duty's zone, or nothing.
func nextDue(d *semperv1.Duty) string {
	if len(d.NextDue) == 0 {
		return ""
	}
	t := d.NextDue[0].AsTime()
	if loc, err := duty.LoadZone(d.TimeZone); err == nil {
		t = t.In(loc)
	}
	return " Next due " + t.Format("Mon 2 Jan 15:04") + "."
}

// short is a duration without zero units: 15m, 12h, 1h30m.
func short(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}
