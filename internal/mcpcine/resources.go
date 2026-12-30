package mcpcine

import (
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/ledgerdoc"
	"github.com/bdkaizer/cine-harness2go/internal/mailbox"
)

func (s *Server) listResources() []map[string]any {
	var out []map[string]any
	for _, repo := range s.reg.Repos() {
		if _, err := s.reg.PlanPath(repo); err == nil {
			out = append(out, map[string]any{
				"uri":         "cine://plan/" + repo,
				"name":        repo + " PLAN.md",
				"description": "Architecture & roadmap ledger for " + repo,
				"mimeType":    "text/markdown",
			})
		}
		if _, err := s.reg.BacklogPath(repo); err == nil {
			out = append(out, map[string]any{
				"uri":         "cine://backlog/" + repo + "/deferred",
				"name":        repo + " Deferred Backlog",
				"description": "Open deferred review findings for " + repo,
				"mimeType":    "application/json",
			})
		}
	}
	if _, err := s.reg.RepoDir(domainRepo); err == nil {
		out = append(out, map[string]any{
			"uri":         "cine://glossary/index",
			"name":        "cine-domain Glossary Headings",
			"description": "Canonical shared vocabulary headings from cine-domain/docs/GLOSSARY.md",
			"mimeType":    "application/json",
		})
	}
	out = append(out, map[string]any{
		"uri":         "cine://gdrive/status",
		"name":        "Workflow v3 Google Drive Status",
		"description": "SHA-256 sync state of managed v3 assets, bundle archive sizes, and pending outbox patches",
		"mimeType":    "application/json",
	})
	return out
}

func (s *Server) listResourceTemplates() []map[string]any {
	tpls := []map[string]any{
		{
			"uriTemplate": "cine://plan/{repo}",
			"name":        "Repository Plan",
			"description": "Read PLAN.md / docs/PLAN.md for any cine-family repository",
			"mimeType":    "text/markdown",
		},
		{
			"uriTemplate": "cine://backlog/{repo}/{section}",
			"name":        "Repository Review Backlog",
			"description": "Read deferred or resolved items from docs/REVIEW_BACKLOG.md",
			"mimeType":    "application/json",
		},
		{
			"uriTemplate": "cine://glossary/{term}",
			"name":        "cine-domain Glossary Lookup",
			"description": "Look up canonical vocabulary definitions and JSON schemas by term",
			"mimeType":    "application/json",
		},
	}
	if s.role == RoleOrchestrator {
		tpls = append(tpls, map[string]any{
			"uriTemplate": "cine://session/{session_id}/journal",
			"name":        "Mailbox Worker Session ATIF Journal",
			"description": "Consolidated ATIF status & milestones for a mailbox worker session",
			"mimeType":    "application/json",
		})
	}
	return tpls
}

func (s *Server) readResource(_ context.Context, raw json.RawMessage) (any, *rpcError) {
	var p struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(raw, &p); err != nil || strings.TrimSpace(p.URI) == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "resources/read requires uri"}
	}
	u, err := url.Parse(strings.TrimSpace(p.URI))
	if err != nil || u.Scheme != "cine" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "unsupported resource uri: " + p.URI}
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	switch u.Host {
	case "plan":
		if len(segs) != 1 || segs[0] == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "want cine://plan/{repo}"}
		}
		_, data, rErr := s.reg.ReadPlan(segs[0])
		if rErr != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: rErr.Error()}
		}
		return resourceContent(p.URI, "text/markdown", capText(string(data), MaxToolTextBytes)), nil

	case "backlog":
		if len(segs) < 1 || len(segs) > 2 || segs[0] == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "want cine://backlog/{repo}/{deferred|resolved}"}
		}
		sec := ledgerdoc.SectionDeferred
		if len(segs) == 2 && strings.EqualFold(segs[1], "resolved") {
			sec = ledgerdoc.SectionResolved
		}
		doc, rErr := s.reg.ReadBacklog(segs[0])
		if rErr != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: rErr.Error()}
		}
		rawJSON, _ := json.Marshal(doc.Items(sec))
		return resourceContent(p.URI, "application/json", capText(string(rawJSON), MaxToolTextBytes)), nil

	case "glossary":
		term := ""
		if len(segs) >= 1 && segs[0] != "index" {
			term = segs[0]
		}
		argBytes, _ := json.Marshal(map[string]string{"term": term})
		out, rErr := runVocab(context.Background(), s, argBytes, nil)
		if rErr != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: rErr.Error()}
		}
		rawJSON, _ := json.Marshal(out.Data)
		return resourceContent(p.URI, "application/json", capText(string(rawJSON), MaxToolTextBytes)), nil

	case "gdrive":
		if len(segs) != 1 || segs[0] != "status" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "want cine://gdrive/status"}
		}
		out, rErr := runGDriveStatus(context.Background(), s, json.RawMessage(`{}`), nil)
		if rErr != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: rErr.Error()}
		}
		rawJSON, _ := json.Marshal(out.Data)
		return resourceContent(p.URI, "application/json", capText(string(rawJSON), MaxToolTextBytes)), nil

	case "session":
		if s.role != RoleOrchestrator {
			return nil, &rpcError{Code: codeInvalidParams, Message: "session resources require orchestrator role"}
		}
		if len(segs) != 2 || segs[1] != "journal" || strings.TrimSpace(s.opts.MailboxDir) == "" {
			return nil, &rpcError{Code: codeInvalidParams, Message: "want cine://session/{session_id}/journal with mailbox configured"}
		}
		mb, mErr := mailbox.Open(s.opts.MailboxDir, s.now)
		if mErr != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: mErr.Error()}
		}
		doc, jErr := mb.ReadSessionJournal(segs[0])
		if jErr != nil {
			return nil, &rpcError{Code: codeInvalidParams, Message: jErr.Error()}
		}
		rawJSON, _ := json.Marshal(map[string]any{
			"session_id":   segs[0],
			"journal_path": filepath.ToSlash(mb.JournalPath(segs[0])),
			"record_count": len(doc.Records),
		})
		return resourceContent(p.URI, "application/json", string(rawJSON)), nil

	default:
		return nil, &rpcError{Code: codeInvalidParams, Message: "unknown cine:// resource host: " + u.Host}
	}
}

func resourceContent(uri, mimeType, text string) map[string]any {
	return map[string]any{
		"contents": []map[string]any{{
			"uri":      uri,
			"mimeType": mimeType,
			"text":     text,
		}},
	}
}
