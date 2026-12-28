package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/dalton-hq/semper/internal/config"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/store"
)

func newReplayCmd() *cobra.Command {
	var reparse bool
	cmd := &cobra.Command{
		Use:   "replay [--reparse]",
		Short: "Rebuild the history from what Semper recorded (stop semper serve first)",
		Long: "Replay deletes events and projections and rebuilds them from the recorded inputs, " +
			"with the current normalizer. It contacts no provider and delivers nothing.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			d := depsFrom(cmd.Context())
			path := filepath.Join(config.ResolveHome(d.Getenv, d.UserHome), "semper.db")
			if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
				return plain("No Semper data yet. Run semper serve first.")
			}
			ctx := cmd.Context()
			db, err := store.Open(ctx, path, store.Options{NormalizeVersion: engine.NormalizerVersion})
			if err != nil {
				return err
			}
			defer db.Close()

			w := engine.NewWriter(engine.WriterOptions{Store: engine.NewSQLStore(db.Writer()), Now: d.Now})
			runCtx, cancel := context.WithCancel(ctx)
			done := make(chan struct{})
			go func() { w.Run(runCtx); close(done) }()
			err = w.Replay(ctx)
			cancel()
			<-done
			if err != nil {
				return fmt.Errorf("replay: %w", err)
			}
			if err := store.SetMeta(ctx, db.Writer(), store.MetaNormalizeVersion, strconv.Itoa(engine.NormalizerVersion)); err != nil {
				return err
			}
			var inputs int
			if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM inputs`).Scan(&inputs); err != nil {
				return err
			}
			_ = reparse // raw inputs are always normalized again, so --reparse does the same (ARCHITECTURE 6.5)
			fmt.Fprintf(cmd.OutOrStdout(), "Rebuilt the history from %d inputs.\n", inputs)
			return nil
		},
	}
	cmd.Flags().BoolVar(&reparse, "reparse", false, "normalize raw entries again (always done; kept for clarity)")
	return cmd
}
