package api

import (
	"encoding/hex"
	"slices"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
)

// The fields Claude Duet's logging added to the API (DECISIONS 298 to 301).
// An app or phone built before them reads the schema without them; `buf
// breaking` against the release before checks the rest is unchanged.
var duetNewFields = map[protoreflect.Name][]protoreflect.Name{
	"Message":                         {"handed_at"},
	"ConnectorSetup":                  {"log", "last_reached_at"},
	"ConnectorConnection":             {"unused_since_change"},
	"ListConnectionRequestsResponse":  {"reach"},
	"WatchConnectionRequestsResponse": {"reach"},
}

var duetNewMessages = []protoreflect.Name{"ConnectorLogEntry", "ConnectorReach"}

// duetWire are messages with every new field set, and the bytes they are on
// the wire. web/src/lib/wire.test.ts decodes and encodes the same bytes.
var duetWire = []struct {
	msg proto.Message
	hex string
}{
	{&semperv1.Message{EntryId: "m1", Text: "write the post", Held: true, HandedAt: timestamppb.New(time.Date(2026, 12, 15, 9, 42, 0, 0, time.UTC))}, "0a026d31220e77726974652074686520706f7374e80301c2040608e89684d906"},
	{&semperv1.ConnectorSetup{Provider: "claude-duet", Name: "Claude Duet", On: true,
		Connections: []*semperv1.ConnectorConnection{{Id: "g1", ClientName: "Claude", RedirectHost: "claude.ai",
			CreatedAt: timestamppb.New(time.Date(2026, 12, 14, 19, 45, 0, 0, time.UTC)), UnusedSinceChange: true}},
		Log: []*semperv1.ConnectorLogEntry{{Id: 7, Kind: "refused", Outcome: "unknown_token", Words: "Refused a call with a token Semper does not know.",
			ClientName: "Claude", Host: "calm-heron.trycloudflare.com", FromHost: "brave-otter.trycloudflare.com", Agent: "blog", Tool: "semper_report",
			At: timestamppb.New(time.Date(2026, 12, 15, 9, 31, 0, 0, time.UTC)), LastAt: timestamppb.New(time.Date(2026, 12, 15, 9, 33, 0, 0, time.UTC)), Count: 2, Door: true}},
		LastReachedAt: timestamppb.New(time.Date(2026, 12, 14, 19, 45, 0, 0, time.UTC))}, "0a0b636c617564652d64756574120b436c61756465204475657428017a210a0267311206436c617564651a09636c617564652e6169220608bc8e81d9063001d201bb0108071207726566757365641a0d756e6b6e6f776e5f746f6b656e22315265667573656420612063616c6c2077697468206120746f6b656e2053656d70657220646f6573206e6f74206b6e6f772e2a06436c61756465321c63616c6d2d6865726f6e2e747279636c6f7564666c6172652e636f6d3a1d62726176652d6f747465722e747279636c6f7564666c6172652e636f6d4204626c6f674a0d73656d7065725f7265706f7274520608d49184d9065a0608cc9284d90660026801da010608bc8e81d906"},
	{&semperv1.ListConnectionRequestsResponse{Reach: []*semperv1.ConnectorReach{{Provider: "claude-duet", Name: "Claude Duet", Blocked: "address",
		LastReachedAt: timestamppb.New(time.Date(2026, 12, 14, 19, 45, 0, 0, time.UTC)), AsksToConnect: true,
		AddressChangedAt: timestamppb.New(time.Date(2026, 12, 15, 9, 31, 0, 0, time.UTC))}}}, "1a350a0b636c617564652d64756574120b436c6175646520447565741a0761646472657373220608bc8e81d9062801320608d49184d906"},
}

func wire(t *testing.T, m proto.Message) []byte {
	t.Helper()
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTheDuetFieldsCrossTheWire(t *testing.T) {
	for _, c := range duetWire {
		name := c.msg.ProtoReflect().Descriptor().Name()
		t.Run(string(name), func(t *testing.T) {
			r := c.msg.ProtoReflect()
			for _, f := range duetNewFields[name] {
				if !r.Has(r.Descriptor().Fields().ByName(f)) {
					t.Fatalf("the sample does not set %s", f)
				}
			}
			b := wire(t, c.msg)
			if got := hex.EncodeToString(b); got != c.hex {
				t.Errorf("wire = %s, want %s (wire.test.ts decodes the same)", got, c.hex)
			}
			back := c.msg.ProtoReflect().New().Interface()
			if err := proto.Unmarshal(b, back); err != nil || !proto.Equal(back, c.msg) {
				t.Fatalf("binary round trip: %v\n got %v\nwant %v", err, back, c.msg)
			}
			j, err := protojson.Marshal(c.msg)
			if err != nil {
				t.Fatal(err)
			}
			back = c.msg.ProtoReflect().New().Interface()
			if err := protojson.Unmarshal(j, back); err != nil || !proto.Equal(back, c.msg) {
				t.Fatalf("JSON round trip: %v\n%s", err, j)
			}
			// What the app's own code writes reads the same here.
			fromWeb, err := hex.DecodeString(c.hex)
			if err != nil {
				t.Fatal(err)
			}
			back = c.msg.ProtoReflect().New().Interface()
			if err := proto.Unmarshal(fromWeb, back); err != nil || !proto.Equal(back, c.msg) {
				t.Fatalf("the web's bytes: %v\n got %v", err, back)
			}
		})
	}
}

// olderSchema is semper.proto without the fields and messages above: what
// an app or a phone built before them reads.
func olderSchema(t *testing.T) protoreflect.FileDescriptor {
	t.Helper()
	fdp := protodesc.ToFileDescriptorProto(semperv1.File_semper_v1_semper_proto)
	var kept []*descriptorpb.DescriptorProto
	for _, m := range fdp.MessageType {
		if slices.Contains(duetNewMessages, protoreflect.Name(m.GetName())) {
			continue
		}
		if drop := duetNewFields[protoreflect.Name(m.GetName())]; drop != nil {
			m.Field = slices.DeleteFunc(m.Field, func(f *descriptorpb.FieldDescriptorProto) bool {
				return slices.Contains(drop, protoreflect.Name(f.GetName()))
			})
		}
		kept = append(kept, m)
	}
	fdp.MessageType = kept
	old, err := protodesc.NewFile(fdp, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	return old
}

// withoutNew clears the new fields, nested ones too: what an older writer has.
func withoutNew(m protoreflect.Message) {
	for _, f := range duetNewFields[m.Descriptor().Name()] {
		m.Clear(m.Descriptor().Fields().ByName(f))
	}
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList() && fd.Message() != nil:
			for i := 0; i < v.List().Len(); i++ {
				withoutNew(v.List().Get(i).Message())
			}
		case fd.Message() != nil && !fd.IsMap():
			withoutNew(v.Message())
		}
		return true
	})
}

// dropUnknown forgets what a reader did not know, nested messages too.
func dropUnknown(m protoreflect.Message) {
	m.SetUnknown(nil)
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		switch {
		case fd.IsList() && fd.Message() != nil:
			for i := 0; i < v.List().Len(); i++ {
				dropUnknown(v.List().Get(i).Message())
			}
		case fd.Message() != nil && !fd.IsMap():
			dropUnknown(v.Message())
		}
		return true
	})
}

func TestAnOlderAppReadsTheDuetFieldsSafely(t *testing.T) {
	old := olderSchema(t)
	for _, c := range duetWire {
		name := c.msg.ProtoReflect().Descriptor().Name()
		t.Run(string(name), func(t *testing.T) {
			oldOnly := proto.Clone(c.msg)
			withoutNew(oldOnly.ProtoReflect())

			// Newer daemon, older reader: the old fields read the same, and
			// the new ones ride along untouched when it writes the message back.
			o := dynamicpb.NewMessage(old.Messages().ByName(name))
			if err := proto.Unmarshal(wire(t, c.msg), o); err != nil {
				t.Fatal(err)
			}
			back := c.msg.ProtoReflect().New().Interface()
			if err := proto.Unmarshal(wire(t, o), back); err != nil || !proto.Equal(back, c.msg) {
				t.Fatalf("passed through an older reader: %v\n got %v\nwant %v", err, back, c.msg)
			}
			dropUnknown(o.ProtoReflect())
			seen := c.msg.ProtoReflect().New().Interface()
			if err := proto.Unmarshal(wire(t, o), seen); err != nil || !proto.Equal(seen, oldOnly) {
				t.Fatalf("what an older reader sees: %v\n got %v\nwant %v", err, seen, oldOnly)
			}

			// Older writer, newer reader: the new fields are simply unset.
			w := dynamicpb.NewMessage(old.Messages().ByName(name))
			if err := proto.Unmarshal(wire(t, oldOnly), w); err != nil {
				t.Fatal(err)
			}
			got := c.msg.ProtoReflect().New().Interface()
			if err := proto.Unmarshal(wire(t, w), got); err != nil || !proto.Equal(got, oldOnly) {
				t.Fatalf("from an older writer: %v\n got %v", err, got)
			}
			for _, f := range duetNewFields[name] {
				if got.ProtoReflect().Has(got.ProtoReflect().Descriptor().Fields().ByName(f)) {
					t.Errorf("%s is set from an older writer", f)
				}
			}
		})
	}
}
