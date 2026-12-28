package api

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"time"

	"connectrpc.com/connect"

	semperv1 "github.com/dalton-hq/semper/gen/semper/v1"
	"github.com/dalton-hq/semper/internal/attach"
	"github.com/dalton-hq/semper/internal/fact"
	"github.com/dalton-hq/semper/internal/provider"
)

// Files a person attaches to a message (DECISIONS 133). UploadAttachment keeps
// one in the attachments folder and answers its id; SendPrompt names files by
// id; the outbox reads their bytes at delivery. The app shows an image only
// from AttachmentsPath, behind the session, never from a provider's address.

// AttachmentsPath is where the daemon serves kept files: /attachments/<id>.
const AttachmentsPath = "/attachments/"

// MaxUploadBytes is the most one UploadAttachment request may carry: a file at
// attach.MaxBytes, in base64 inside JSON, with room for the rest.
const MaxUploadBytes = attach.MaxBytes*4/3 + 64<<10

// attachmentsCSP keeps a kept file inert if it is ever opened on its own: no
// scripts, no styles from anywhere, no network, its own origin.
const attachmentsCSP = "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; frame-ancestors 'self'; sandbox"

// UploadAttachment keeps one file on this computer. Nothing goes to any agent.
func (s *Service) UploadAttachment(_ context.Context, req *connect.Request[semperv1.UploadAttachmentRequest]) (*connect.Response[semperv1.UploadAttachmentResponse], error) {
	if s.opt.Files == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper cannot keep files.")
	}
	m := req.Msg
	name := attach.CleanName(m.Name)
	meta, err := s.opt.Files.Put(name, m.MimeType, m.Data)
	var r *attach.Refusal
	if errors.As(err, &r) {
		return nil, refuse(connect.CodeInvalidArgument, r.Words)
	}
	if err != nil {
		return nil, internal("keep the file", err)
	}
	a := toAttachment(fact.Attachment{ID: meta.ID, Name: name, MIME: meta.MIME, Size: meta.Size, Width: meta.Width, Height: meta.Height})
	a.Kept = true
	return connect.NewResponse(&semperv1.UploadAttachmentResponse{Attachment: a}), nil
}

// sendFiles checks the files a send names: each kept, each once, and within
// what the agent's provider takes. It returns them as the send records them,
// with the type and size Semper read, never the client's.
func (s *Service) sendFiles(p provider.ID, req []*semperv1.Attachment) ([]fact.Attachment, error) {
	if len(req) == 0 {
		return nil, nil
	}
	if s.opt.Files == nil {
		return nil, refuse(connect.CodeUnimplemented, "This Semper cannot send files.")
	}
	if len(req) > attach.MaxFiles {
		return nil, refuse(connect.CodeInvalidArgument, fmt.Sprintf("Semper sends at most %d files with one message.", attach.MaxFiles))
	}
	seen := map[string]bool{}
	out := make([]fact.Attachment, 0, len(req))
	var total int64
	for _, a := range req {
		if !attach.ValidID(a.Id) {
			return nil, refuse(connect.CodeInvalidArgument, "A file's id is not one Semper made. Attach it again.")
		}
		if seen[a.Id] {
			continue // the same bytes twice go once
		}
		seen[a.Id] = true
		meta, err := s.opt.Files.Meta(a.Id)
		if errors.Is(err, attach.ErrNotKept) {
			name := attach.CleanName(a.Name)
			if name == "" {
				name = "a file"
			}
			return nil, refuse(connect.CodeFailedPrecondition, "Semper no longer has "+name+". Attach it again.")
		}
		if err != nil {
			return nil, internal("read a file's record", err)
		}
		total += meta.Size
		out = append(out, fact.Attachment{ID: meta.ID, Name: attach.CleanName(a.Name), MIME: meta.MIME, Size: meta.Size, Width: meta.Width, Height: meta.Height})
	}
	if total > attach.MaxTotalBytes {
		return nil, refuse(connect.CodeInvalidArgument, fmt.Sprintf("These files add up to %s; Semper sends up to %s with one message.",
			attach.Size(total), attach.Size(attach.MaxTotalBytes)))
	}
	limits := s.caps(p).Attach
	if limits.Name == "" {
		limits.Name = providerName(p)
	}
	if err := limits.Check(out); err != nil {
		return nil, refuse(connect.CodeFailedPrecondition, err.Error())
	}
	for _, f := range out {
		s.opt.Files.Touch(f.ID) // kept another attach.Keep from this send
	}
	return out, nil
}

// providerName names a provider in a sentence when its adapter did not.
func providerName(p provider.ID) string {
	switch p {
	case OfficialProvider:
		return "Grok Bot"
	case "hermes":
		return "Hermes"
	case "claude":
		return "Claude"
	case "claude-routines":
		return "A Claude Code routine"
	case "claude-desktop":
		return "A Claude Desktop task"
	}
	return string(p)
}

func toAttachment(f fact.Attachment) *semperv1.Attachment {
	return &semperv1.Attachment{Id: f.ID, Name: f.Name, MimeType: f.MIME, SizeBytes: f.Size, Width: int32(f.Width), Height: int32(f.Height)}
}

// attachmentsOf converts a message's files, saying which Semper still keeps.
func (s *Service) attachmentsOf(list []fact.Attachment) []*semperv1.Attachment {
	if len(list) == 0 {
		return nil
	}
	out := make([]*semperv1.Attachment, 0, len(list))
	for _, f := range list {
		a := toAttachment(f)
		a.Kept = s.opt.Files != nil && f.ID != "" && s.opt.Files.Has(f.ID)
		out = append(out, a)
	}
	return out
}

// limitsOf is what a provider takes, for the composer.
func limitsOf(p provider.ID, l provider.AttachLimits) *semperv1.AttachmentLimits {
	out := &semperv1.AttachmentLimits{Images: l.Images(), Files: l.Files(), MaxFiles: int32(l.MaxFiles),
		MaxImageBytes: l.MaxImageBytes, MaxFileBytes: l.MaxFileBytes, MaxTotalBytes: l.MaxTotalBytes, MimeTypes: l.Types, WhyNot: l.WhyNot,
		MaxTextBytes: l.MaxTextBytes, MaxImageSide: int32(l.MaxImageSide)}
	if l.Name != providerName(p) {
		out.Name = l.Name
	}
	if len(l.Types) == 0 && out.WhyNot == "" {
		out.WhyNot = providerName(p) + " takes text only."
	}
	return out
}

// AttachmentsHandler serves kept files at AttachmentsPath<id>, behind the
// guard's session check. An image is shown inline with its type; anything
// else downloads. Each answer carries a policy that runs nothing, and the
// type Semper read from the bytes, never sniffed again by the browser.
func AttachmentsHandler(files *attach.Store) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "Only GET.", http.StatusMethodNotAllowed)
			return
		}
		id := strings.TrimPrefix(r.URL.Path, AttachmentsPath)
		if files == nil || !attach.ValidID(id) {
			http.NotFound(w, r)
			return
		}
		f, meta, err := files.Open(id)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		h := w.Header()
		h.Set("Content-Security-Policy", attachmentsCSP)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Cache-Control", "private, max-age=31536000, immutable")
		h.Set("Cross-Origin-Resource-Policy", "same-origin")
		h.Set("Content-Type", contentType(meta.MIME))
		disposition := "attachment"
		if attach.IsImage(meta.MIME) {
			disposition = "inline"
		}
		name := attach.CleanName(r.URL.Query().Get("name"))
		if name == "" {
			name = "file"
		}
		h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
		http.ServeContent(w, r, "", time.Time{}, f)
	})
}

// contentType is the header for a kept type: text gets its charset.
func contentType(m string) string {
	if strings.HasPrefix(m, "text/") || m == attach.JSON {
		return m + "; charset=utf-8"
	}
	return m
}
