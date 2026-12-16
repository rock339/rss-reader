package server

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"rssreader/internal/store"
)

type opmlDocument struct {
	XMLName xml.Name `xml:"opml"`
	Version string   `xml:"version,attr"`
	Head    opmlHead `xml:"head"`
	Body    opmlBody `xml:"body"`
}

type opmlHead struct {
	Title string `xml:"title"`
}

type opmlBody struct {
	Outlines []opmlOutline `xml:"outline"`
}

type opmlOutline struct {
	Text     string        `xml:"text,attr"`
	Title    string        `xml:"title,attr"`
	Type     string        `xml:"type,attr"`
	XMLURL   string        `xml:"xmlUrl,attr"`
	HTMLURL  string        `xml:"htmlUrl,attr"`
	Children []opmlOutline `xml:"outline"`
}

func (s *Server) handleImportOPML(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 15<<20)
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "invalid multipart form", nil)
		return
	}
	file, _, err := r.FormFile("file")
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "file field is required", nil)
		return
	}
	defer func() { _ = file.Close() }() // multipart part is fully buffered above
	body, err := io.ReadAll(io.LimitReader(file, 5<<20))
	if err != nil {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "cannot read OPML", nil)
		return
	}
	var doc opmlDocument
	if err := xml.Unmarshal(body, &doc); err != nil {
		writeProblem(w, r, http.StatusUnprocessableEntity, "validation_failed", "invalid OPML: "+err.Error(), nil)
		return
	}
	u := userFrom(r)
	folderID := strings.TrimSpace(r.FormValue("folder_id"))
	var folderPtr *string
	if folderID != "" {
		folderPtr = &folderID
	}
	existing, _ := s.store.ListFolders(u.ID)
	folders := make(map[string]string, len(existing))
	for _, f := range existing {
		folders[f.Name] = f.ID
	}
	result := opmlImportResult{Errors: make([]opmlImportError, 0)}
	importedSubs := make([]string, 0)
	var walk func(outlines []opmlOutline, parent *string)
	walk = func(outlines []opmlOutline, parent *string) {
		for _, o := range outlines {
			if result.Imported+result.Skipped+len(result.Errors) >= 1000 {
				result.Errors = append(result.Errors, opmlImportError{Message: "import limit of 1000 entries reached"})
				return
			}
			if strings.TrimSpace(o.XMLURL) != "" {
				sub, err := s.store.CreateSubscription(u.ID, store.CreateSubscriptionParams{URL: o.XMLURL, FolderID: parent, Title: o.Title})
				if err != nil {
					if errors.Is(err, store.ErrExists) {
						result.Skipped++
					} else {
						result.Errors = append(result.Errors, opmlImportError{URL: o.XMLURL, Title: o.Title, Message: err.Error()})
					}
					continue
				}
				result.Imported++
				importedSubs = append(importedSubs, sub.ID)
				continue
			}
			if len(o.Children) == 0 {
				continue
			}
			name := strings.TrimSpace(o.Title)
			if name == "" {
				name = strings.TrimSpace(o.Text)
			}
			if name == "" {
				walk(o.Children, parent)
				continue
			}
			id, ok := folders[name]
			if !ok {
				f, err := s.store.CreateFolder(u.ID, name, len(folders))
				if err != nil {
					if errors.Is(err, store.ErrExists) {
						id = folders[name]
					} else {
						result.Errors = append(result.Errors, opmlImportError{Title: name, Message: err.Error()})
						continue
					}
				} else {
					id = f.ID
					folders[name] = id
					result.FoldersCreated++
				}
			}
			walk(o.Children, &id)
		}
	}
	walk(doc.Body.Outlines, folderPtr)
	s.startBackground(func(ctx context.Context) {
		sem := make(chan struct{}, 4)
		var wg sync.WaitGroup
		for _, id := range importedSubs {
			if ctx.Err() != nil {
				break
			}
			wg.Add(1)
			go func(id string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					return
				}
				defer func() { <-sem }()
				_, _ = s.refreshSubscription(ctx, u.ID, id)
			}(id)
		}
		wg.Wait()
	})
	writeJSON(w, http.StatusOK, result)
}

type opmlImportResult struct {
	Imported       int               `json:"imported"`
	Skipped        int               `json:"skipped"`
	FoldersCreated int               `json:"folders_created"`
	Errors         []opmlImportError `json:"errors"`
}

type opmlImportError struct {
	URL     string `json:"url,omitempty"`
	Title   string `json:"title,omitempty"`
	Message string `json:"message"`
}

func (s *Server) handleExportOPML(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r)
	folders, err := s.store.ListFolders(u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	subs, err := s.store.ListSubscriptions(u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	byFolder := make(map[string][]store.Subscription)
	var loose []store.Subscription
	for _, sub := range subs {
		if sub.FolderID == nil {
			loose = append(loose, sub)
		} else {
			byFolder[*sub.FolderID] = append(byFolder[*sub.FolderID], sub)
		}
	}
	doc := opmlDocument{Version: "2.0", Head: opmlHead{Title: "RSS Reader subscriptions"}}
	for _, f := range folders {
		o := opmlOutline{Text: f.Name, Title: f.Name}
		for _, sub := range byFolder[f.ID] {
			o.Children = append(o.Children, opmlOutline{Text: sub.Title, Title: sub.Title, Type: "rss", XMLURL: sub.URL, HTMLURL: deref(sub.SiteURL)})
		}
		doc.Body.Outlines = append(doc.Body.Outlines, o)
	}
	for _, sub := range loose {
		doc.Body.Outlines = append(doc.Body.Outlines, opmlOutline{Text: sub.Title, Title: sub.Title, Type: "rss", XMLURL: sub.URL, HTMLURL: deref(sub.SiteURL)})
	}
	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="subscriptions.opml"`)
	_, _ = fmt.Fprintf(w, "%s%s\n", xml.Header, out)
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
