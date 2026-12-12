package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSwitchShareTitleRecovery(t *testing.T) {
	// No capture process: only use a stable HWND to exercise IsWindow and the target file.
	hwnd, _, _ := user32.NewProc("GetDesktopWindow").Call()
	requests := make(chan roomRequest, 3)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in roomRequest
		json.NewDecoder(r.Body).Decode(&in)
		requests <- in
		http.Error(w, "retry", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	old := &RoomState{You: "me", Share: &Share{MemberID: "me", Seq: 7, Ready: true, Title: "old"}}
	c := &Controller{dataDir: t.TempDir(), roomURL: srv.URL, token: "a", host: &proc{done: make(chan struct{})}, state: old}
	if err := os.MkdirAll(filepath.Dir(captureFile(c.dataDir)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := c.SwitchShare(0, "closed"); err == nil {
		t.Fatal("accepted a closed window")
	}
	if err := c.SwitchShare(int64(hwnd), "new"); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		select {
		case req := <-requests:
			if req.ShareSeq != 7 || req.Title != "new" || req.Action != "title" {
				t.Fatalf("wrong title request: %+v", req)
			}
		case <-time.After(time.Second):
			t.Fatal("no title update")
		}
		for end := time.Now().Add(time.Second); ; time.Sleep(time.Millisecond) {
			c.mu.Lock()
			busy := c.syncingTitle
			c.mu.Unlock()
			if !busy {
				break
			}
			if time.Now().After(end) {
				t.Fatal("title sync stuck")
			}
		}
		v := c.State()
		if v.Room.Share.Title != "new" || old.Share.Title != "old" || !strings.Contains(v.ShareNote, "未同步") {
			t.Fatalf("local state after 503: %+v %q", v.Room.Share, v.ShareNote)
		}
		// A stale heartbeat causes one retry; a matching title confirms a lost response.
		st, sh := *old, *old.Share
		if i == 1 {
			sh.Title = "new"
		}
		st.Share = &sh
		c.mu.Lock()
		c.state = &st
		c.reconcile()
		c.mu.Unlock()
	}
	if b, err := os.ReadFile(captureFile(c.dataDir)); err != nil || string(b) != strconv.FormatUint(uint64(hwnd), 10) || c.State().ShareNote != "" {
		t.Fatalf("target %q, note %q, err %v", b, c.State().ShareNote, err)
	}
}
