package server

import (
	"net/http"
	"strings"
)

// Minimal Google Reader compatibility subset: ClientLogin, token,
// subscription/list, unread-count, edit-tag (read/unread/starred).

func (s *Server) handleGReaderClientLogin(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeProblem(w, r, http.StatusBadRequest, "invalid_request", "invalid form", nil)
		return
	}
	email := r.FormValue("Email")
	password := r.FormValue("Passwd")
	u, err := s.store.Authenticate(email, password)
	if err != nil {
		s.recordAuth(r, email, "", false, "invalid_credentials")
		http.Error(w, "Error=BadAuthentication", http.StatusUnauthorized)
		return
	}
	s.recordAuth(r, email, u.ID, true, "ok")
	token, _, _, err := s.store.CreateAPIToken(u.ID, "greader", "read write", 0)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("SID=" + token + "\nLSID=" + token + "\nAuth=" + token + "\n"))
}

func rawToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if strings.HasPrefix(h, "GoogleLogin ") {
		t := strings.TrimSpace(strings.TrimPrefix(h, "GoogleLogin "))
		t = strings.TrimPrefix(t, "auth=")
		return strings.TrimSpace(t)
	}
	if strings.HasPrefix(h, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
	}
	return ""
}

func (s *Server) handleGReaderToken(w http.ResponseWriter, r *http.Request) {
	tok := rawToken(r)
	if tok == "" {
		http.Error(w, "missing token", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(tok))
}

func (s *Server) handleGReaderSubscriptions(w http.ResponseWriter, r *http.Request) {
	subs, err := s.store.ListSubscriptions(userFrom(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type category struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	type sub struct {
		ID         string     `json:"id"`
		Title      string     `json:"title"`
		Categories []category `json:"categories"`
		URL        string     `json:"url"`
		HTMLURL    string     `json:"htmlUrl,omitempty"`
		SortID     string     `json:"sortid,omitempty"`
	}
	folders, _ := s.store.ListFolders(userFrom(r).ID)
	folderNames := make(map[string]string, len(folders))
	for _, f := range folders {
		folderNames[f.ID] = f.Name
	}
	out := make([]sub, 0, len(subs))
	for _, x := range subs {
		item := sub{ID: "feed/" + x.ID, Title: x.Title, URL: x.URL, Categories: []category{}}
		if x.SiteURL != nil {
			item.HTMLURL = *x.SiteURL
		}
		if x.FolderID != nil {
			label := folderNames[*x.FolderID]
			if label == "" {
				label = *x.FolderID
			}
			item.Categories = append(item.Categories, category{ID: "user/-/label/" + label, Label: label})
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": out})
}

func (s *Server) handleGReaderUnreadCount(w http.ResponseWriter, r *http.Request) {
	subs, err := s.store.ListSubscriptions(userFrom(r).ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	type unread struct {
		ID    string `json:"id"`
		Count int    `json:"count"`
	}
	total := 0
	items := make([]unread, 0, len(subs)+1)
	for _, x := range subs {
		items = append(items, unread{ID: "feed/" + x.ID, Count: x.UnreadCount})
		total += x.UnreadCount
	}
	items = append(items, unread{ID: "user/-/state/com.google/reading-list", Count: total})
	writeJSON(w, http.StatusOK, map[string]any{"max": total, "unreadcounts": items})
}

func (s *Server) handleGReaderEditTag(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	ids := r.Form["i"]
	if len(ids) == 0 {
		http.Error(w, "missing item", http.StatusBadRequest)
		return
	}
	for _, raw := range ids {
		id := normalizeGReaderID(raw)
		var read, starred *bool
		if strings.Contains(r.Form.Get("a"), "com.google/read") {
			v := true
			read = &v
		}
		if strings.Contains(r.Form.Get("r"), "com.google/read") {
			v := false
			read = &v
		}
		if strings.Contains(r.Form.Get("a"), "com.google/starred") {
			v := true
			starred = &v
		}
		if strings.Contains(r.Form.Get("r"), "com.google/starred") {
			v := false
			starred = &v
		}
		if read == nil && starred == nil {
			continue
		}
		_, _, _ = s.store.SetArticleState(userFrom(r).ID, id, read, starred)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("OK"))
}

func normalizeGReaderID(raw string) string {
	raw = strings.TrimSpace(raw)
	if i := strings.LastIndex(raw, "/"); i >= 0 && strings.Contains(raw, "reader/item") {
		return raw[i+1:]
	}
	return raw
}
