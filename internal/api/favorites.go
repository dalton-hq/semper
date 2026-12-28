package api

import (
	"context"
	"errors"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
)

// Favorites (DECISIONS 114): an agent or a saved group starred to keep it at
// the top of the sidebar. Starring is a command input, so every app on this
// Semper shows the same ones. Nothing here sends anything to an agent.

// FavoriteRecorder records a star or an unstar (the writer's RecordFavorite).
type FavoriteRecorder interface {
	RecordFavorite(ctx context.Context, c engine.CommandInput) (engine.FavoriteRow, error)
}

// FavoriteRecorderFunc is a FavoriteRecorder.
type FavoriteRecorderFunc func(ctx context.Context, c engine.CommandInput) (engine.FavoriteRow, error)

func (f FavoriteRecorderFunc) RecordFavorite(ctx context.Context, c engine.CommandInput) (engine.FavoriteRow, error) {
	return f(ctx, c)
}

func toFavorite(f engine.FavoriteRow) *semperv1.Favorite {
	out := &semperv1.Favorite{Starred: f.Starred, StarredAt: ts(f.StarredAt)}
	if f.Kind == engine.FavoriteGroup {
		out.GroupId = f.Ref
	} else {
		out.BotKey = f.Ref
	}
	return out
}

// starredFavorites reads every star, in the order starred.
func starredFavorites(ctx context.Context, q engine.Queryer) ([]*semperv1.Favorite, error) {
	rows, err := engine.StarredFavorites(ctx, q)
	if err != nil {
		return nil, internal("favorites", err)
	}
	out := make([]*semperv1.Favorite, 0, len(rows))
	for _, f := range rows {
		out = append(out, toFavorite(f))
	}
	return out, nil
}

func errNoFavorites() error {
	return refuse(connect.CodeUnimplemented, "Favorites cannot be changed in this Semper.")
}

// SetFavorite stars or unstars one agent or one saved group. A star needs an
// agent still at its provider or a group that is not archived; an unstar
// needs neither. Asking for what is already so records nothing.
func (s *Service) SetFavorite(ctx context.Context, req *connect.Request[semperv1.SetFavoriteRequest]) (*connect.Response[semperv1.SetFavoriteResponse], error) {
	if s.opt.Favorites == nil {
		return nil, errNoFavorites()
	}
	m := req.Msg
	fc := &engine.FavoriteCommand{Starred: m.Starred}
	switch {
	case m.BotKey == "" && m.GroupId == "":
		return nil, refuse(connect.CodeInvalidArgument, "Say which agent or group to star.")
	case m.BotKey != "" && m.GroupId != "":
		return nil, refuse(connect.CodeInvalidArgument, "Star one agent or one group at a time.")
	case m.BotKey != "":
		fc.Kind, fc.Ref = engine.FavoriteAgent, m.BotKey
	default:
		fc.Kind, fc.Ref = engine.FavoriteGroup, m.GroupId
	}
	f, err := s.opt.Favorites.RecordFavorite(ctx, engine.CommandInput{Kind: engine.CommandFavorite, Favorite: fc})
	if err != nil {
		return nil, s.favoriteRefusal(ctx, fc, err)
	}
	return connect.NewResponse(&semperv1.SetFavoriteResponse{Favorite: toFavorite(f)}), nil
}

// favoriteRefusal says why a star was refused, with the agent's or group's name.
func (s *Service) favoriteRefusal(ctx context.Context, fc *engine.FavoriteCommand, err error) error {
	q := steady{s.opt.Reader}
	switch {
	case errors.Is(err, engine.ErrNotFound) && fc.Kind == engine.FavoriteGroup:
		return refuse(connect.CodeNotFound, "There is no such group.")
	case errors.Is(err, engine.ErrNotFound):
		return refuse(connect.CodeNotFound, "Semper does not know the agent "+fc.Ref+".")
	case errors.Is(err, engine.ErrFavoriteUnavailable) && fc.Kind == engine.FavoriteGroup:
		name := "This group"
		if g, ok, gerr := engine.GroupByID(ctx, q, fc.Ref); gerr == nil && ok {
			name = g.Name
		}
		return refuse(connect.CodeFailedPrecondition, name+" is archived. Restore it to star it.")
	case errors.Is(err, engine.ErrFavoriteUnavailable):
		name, app := fc.Ref, "its provider"
		if p, id, ok := SplitBotKey(fc.Ref); ok {
			app = appName(p)
			if b, found, berr := engine.BotByID(ctx, q, p, id); berr == nil && found && b.Name != "" {
				name = b.Name
			}
		}
		return refuse(connect.CodeFailedPrecondition, name+" was removed from "+app+", so it cannot be starred.")
	}
	return internal("favorite", err)
}
