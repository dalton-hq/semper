package api

import (
	"context"
	"unicode/utf8"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/engine"
	"github.com/dalton-hq/semper/internal/outputs"
	"github.com/dalton-hq/semper/internal/provider"
)

const (
	maxOutputQuery = 200
	defaultOutputs = 100
	maxOutputs     = 500
	// outputRows caps the artifacts one list reads, newest first: years of
	// an agent's links, and a short read.
	outputRows = 20000
)

// ListOutputs lists what agents made and linked (DECISIONS 152, 153): one
// agent's or every agent's, matched against the words and the facet, from
// the projections in one read. It records nothing and sends nothing.
func (s *Service) ListOutputs(ctx context.Context, req *connect.Request[semperv1.ListOutputsRequest]) (*connect.Response[semperv1.ListOutputsResponse], error) {
	m := req.Msg
	if utf8.RuneCountInString(m.Query) > maxOutputQuery {
		return nil, refuse(connect.CodeInvalidArgument, "Search with at most 200 characters.")
	}
	limit := int(m.Limit)
	switch {
	case limit <= 0:
		limit = defaultOutputs
	case limit > maxOutputs:
		limit = maxOutputs
	}
	var p provider.ID
	var botID string
	if m.BotKey != "" {
		var ok bool
		if p, botID, ok = SplitBotKey(m.BotKey); !ok {
			return nil, refuse(connect.CodeInvalidArgument, "That is not an agent Semper knows.")
		}
	}
	var res outputs.Result
	err := readTx(ctx, s.opt.Reader, func(tx engine.Queryer) error {
		arts, err := engine.ArtifactsNewest(ctx, tx, p, botID, outputRows)
		if err != nil {
			return internal("outputs", err)
		}
		rows := make([]outputs.Row, len(arts))
		for i, a := range arts {
			rows[i] = outputs.Row{BotKey: BotKey(a.Provider, a.BotID), Artifact: a.ArtifactRow}
		}
		res = outputs.Search(outputs.Collect(rows), outputs.ParseQuery(m.Query), m.Facet)
		return nil
	})
	if err != nil {
		return nil, asConnect("outputs", err)
	}
	out := &semperv1.ListOutputsResponse{Total: int32(res.Total)}
	for i, o := range res.Outputs {
		if i == limit {
			break
		}
		out.Outputs = append(out.Outputs, &semperv1.Output{
			BotKey: o.BotKey, Url: o.URL, Title: o.Title, Context: o.Context, Tool: o.Tool, Host: o.Host, Kind: o.Kind,
			Made: o.Made, At: ts(o.At), RunId: o.RunID, Runs: int32(o.Runs),
		})
	}
	for _, f := range res.Facets {
		out.Facets = append(out.Facets, &semperv1.OutputFacet{Key: f.Key, Label: f.Label, Count: int32(f.Count)})
	}
	return connect.NewResponse(out), nil
}
