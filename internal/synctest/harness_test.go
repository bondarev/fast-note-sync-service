// Added by the bondarev/fast-note-sync-service fork.

// Package synctest replays plugin sync sessions against a real server: the application
// container, the router, a throwaway SQLite database and real WebSocket connections.
//
// It is a separate package because the router imports websocket_router, so an in-package test
// there could not boot the whole server without an import cycle.
package synctest

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-playground/locales/en"
	"github.com/go-playground/locales/zh"
	ut "github.com/go-playground/universal-translator"
	"github.com/lxzan/gws"
	"go.uber.org/zap"

	internalApp "github.com/haierkeys/fast-note-sync-service/internal/app"
	"github.com/haierkeys/fast-note-sync-service/internal/dao"
	"github.com/haierkeys/fast-note-sync-service/internal/dto"
	"github.com/haierkeys/fast-note-sync-service/internal/routers"
	"github.com/haierkeys/fast-note-sync-service/internal/upgrade"
	"github.com/haierkeys/fast-note-sync-service/pkg/util"
)

const testVault = "Brain"

type envelope struct {
	Code    int             `json:"code"`
	Status  bool            `json:"status"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
	Context string          `json:"context"`
}

type server struct {
	t     *testing.T
	app   *internalApp.App
	srv   *httptest.Server
	token string
}

// newServer boots the full service in a temp directory and returns it with a sync token.
func newServer(t *testing.T) *server {
	t.Helper()
	gin.SetMode(gin.ReleaseMode)

	// Not t.TempDir(): background goroutines (size counters, link index, delayed history) may
	// write for a moment after Close, and t.TempDir's single RemoveAll would then fail.
	dir, err := os.MkdirTemp("", "synctest-")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	t.Cleanup(func() {
		for i := 0; i < 60; i++ {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
	})
	// Note content and per-user databases live under paths relative to the working directory.
	// The directory is not restored afterwards: background writers that finish after the test
	// would otherwise create storage/ inside the source tree.
	if err := os.Chdir(dir); err != nil {
		t.Fatalf("chdir: %v", err)
	}

	cfgPath := filepath.Join(dir, "config.yaml")
	cfgYAML := fmt.Sprintf(`server:
  run-mode: release
  http-port: "127.0.0.1:0"
app:
  temp-path: %q
database:
  type: sqlite
  path: %q
  auto-migrate: true
  enable-write-queue: true
log:
  level: error
  file: %q
security:
  auth-token-key: %q
  token-expiry: "30d"
user:
  register-is-enable: true
  admin-uid: 0
`, filepath.Join(dir, "temp"), filepath.Join(dir, "db", "db.sqlite3"), filepath.Join(dir, "logs", "log.log"), randomHex(t, 32))
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	for _, d := range []string{"temp", "db", "logs"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
	}

	cfg, _, err := internalApp.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load config: %v", err)
	}
	logger := zap.NewNop()
	db, err := dao.NewEngine(cfg.Database, logger)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := upgrade.Execute(db, logger, internalApp.Version, &cfg.Database, &cfg.UserDatabase); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	appContainer, err := internalApp.NewApp(cfg, logger, db, embed.FS{})
	if err != nil {
		t.Fatalf("app container: %v", err)
	}
	router := routers.NewRouter(embed.FS{}, appContainer, ut.New(en.New(), en.New(), zh.New()))
	srv := httptest.NewServer(router)
	t.Cleanup(func() {
		srv.Close()
		_ = appContainer.Close()
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
		time.Sleep(100 * time.Millisecond)
	})

	s := &server{t: t, app: appContainer, srv: srv}
	s.bootstrap()
	return s
}

func (s *server) bootstrap() {
	s.t.Helper()
	password := randomHex(s.t, 16)
	reg := s.rest("POST", "/api/user/register", map[string]any{
		"username": "owner", "password": password, "confirmPassword": password, "email": "owner@example.invalid",
	}, "")
	if reg.Code != 1 {
		s.t.Fatalf("register: %d %s", reg.Code, reg.Message)
	}
	var d struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(reg.Data, &d)
	web := d.Token
	if r := s.rest("POST", "/api/vault", map[string]any{"vault": testVault}, web); r.Code != 1 && r.Code != 2 {
		s.t.Fatalf("create vault: %d %s", r.Code, r.Message)
	}
	tok := s.rest("POST", "/api/token", map[string]any{
		"clientType": "obsidian", "vaults": testVault, "expiredDays": 30, "scope": "rest,ws",
	}, web)
	if tok.Code != 1 {
		s.t.Fatalf("issue token: %d %s", tok.Code, tok.Message)
	}
	_ = json.Unmarshal(tok.Data, &d)
	s.token = d.Token
}

func (s *server) rest(method, path string, body any, token string) envelope {
	s.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, s.srv.URL+path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("token", token)
	}
	req.Header.Set("x-client", "webgui")
	resp, err := s.srv.Client().Do(req)
	if err != nil {
		s.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var env envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		s.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
	}
	return env
}

// purgeDeleted physically removes every soft-deleted note, as the retention task does once
// soft-delete-retention-time has passed.
func (s *server) purgeDeleted() {
	s.t.Helper()
	if err := s.app.NoteService.CleanupByTime(context.Background(), time.Now().Add(time.Hour).UnixMilli()); err != nil {
		s.t.Fatalf("purge: %v", err)
	}
}

// listSince returns what an incremental NoteSync with this lastTime compares against.
func (s *server) listSince(lastTime int64) []*dto.NoteDTO {
	s.t.Helper()
	list, err := s.app.NoteService.ListByLastTime(context.Background(), 1, &dto.NoteSyncRequest{Vault: testVault, LastTime: lastTime})
	if err != nil {
		s.t.Fatalf("list since %d: %v", lastTime, err)
	}
	return list
}

// liveNote reports whether the server holds a non-deleted note at path.
func (s *server) liveNote(path string) bool {
	s.t.Helper()
	n, err := s.app.NoteService.Get(context.Background(), 1, &dto.NoteGetRequest{
		Vault: testVault, Path: path, PathHash: util.EncodeHash32(path),
	})
	return err == nil && n != nil && n.Action != "delete"
}

// message is one server frame: "Action|{envelope}".
type message struct {
	Action string
	Env    envelope
}

// device is one plugin connection speaking the JSON protocol plugin 2.4.0 uses.
type device struct {
	gws.BuiltinEventHandler
	t      *testing.T
	s      *server
	name   string
	conn   *gws.Conn
	mu     sync.Mutex
	inbox  chan message
	closed chan struct{}
}

func (s *server) connect(name string) *device {
	s.t.Helper()
	d := &device{t: s.t, s: s, name: name, inbox: make(chan message, 1024), closed: make(chan struct{})}
	addr := "ws" + strings.TrimPrefix(s.srv.URL, "http") + "/api/user/sync?client=obsidian&clientName=" + name + "&clientVersion=2.4.0&lang=en"
	conn, _, err := gws.NewClient(d, &gws.ClientOption{Addr: addr})
	if err != nil {
		s.t.Fatalf("dial %s: %v", name, err)
	}
	d.conn = conn
	go conn.ReadLoop()
	s.t.Cleanup(func() { _ = conn.WriteClose(1000, nil) })
	d.send("Authorization", s.token)
	if m := d.expect("Authorization"); m.Env.Code != 1 {
		s.t.Fatalf("%s auth: %d %s", name, m.Env.Code, m.Env.Message)
	}
	return d
}

func (d *device) OnMessage(_ *gws.Conn, m *gws.Message) {
	defer m.Close()
	raw := m.Data.String()
	i := strings.Index(raw, "|")
	if i < 0 {
		return
	}
	var env envelope
	_ = json.Unmarshal([]byte(raw[i+1:]), &env)
	d.inbox <- message{Action: raw[:i], Env: env}
}

func (d *device) OnClose(*gws.Conn, error) { close(d.closed) }

func (d *device) send(action string, payload any) {
	d.t.Helper()
	var body string
	if s, ok := payload.(string); ok {
		body = s
	} else {
		b, _ := json.Marshal(payload)
		body = string(b)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.conn.WriteString(action + "|" + body); err != nil {
		d.t.Fatalf("%s send %s: %v", d.name, action, err)
	}
}

// expect waits for the next frame with the given action, skipping broadcasts of other kinds.
func (d *device) expect(action string) message {
	d.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case m := <-d.inbox:
			if m.Action == action {
				return m
			}
		case <-timeout:
			d.t.Fatalf("%s: no %s within 5s", d.name, action)
		}
	}
}

// note is a vault file as the plugin reports it.
type note struct {
	Path    string
	Content string
	Mtime   int64
	Ctime   int64
}

func (n note) checkItem() map[string]any {
	return map[string]any{
		"path": n.Path, "pathHash": util.EncodeHash32(n.Path),
		"contentHash": util.EncodeHash32(n.Content), "mtime": n.Mtime, "ctime": n.Ctime,
		"size": len(n.Content),
	}
}

// modify uploads a note like the plugin's NoteModify and waits for the ack.
func (d *device) modify(n note) {
	d.t.Helper()
	d.send("NoteModify", map[string]any{
		"vault": testVault, "path": n.Path, "pathHash": util.EncodeHash32(n.Path),
		"content": n.Content, "contentHash": util.EncodeHash32(n.Content),
		"mtime": n.Mtime, "ctime": n.Ctime, "baseHashMissing": true,
	})
	if m := d.expect("NoteModifyAck"); m.Env.Code != 1 {
		d.t.Fatalf("%s modify %s: %d %s", d.name, n.Path, m.Env.Code, m.Env.Message)
	}
}

func (d *device) rename(oldPath, newPath string) {
	d.t.Helper()
	d.send("NoteRename", map[string]any{
		"vault": testVault, "path": newPath, "pathHash": util.EncodeHash32(newPath),
		"oldPath": oldPath, "oldPathHash": util.EncodeHash32(oldPath),
	})
	if m := d.expect("NoteRenameAck"); m.Env.Code != 1 {
		d.t.Fatalf("%s rename %s: %d %s", d.name, oldPath, m.Env.Code, m.Env.Message)
	}
}

func (d *device) remove(path string) {
	d.t.Helper()
	d.send("NoteDelete", map[string]any{"vault": testVault, "path": path, "pathHash": util.EncodeHash32(path)})
	if m := d.expect("NoteDeleteAck"); m.Env.Code != 1 {
		d.t.Fatalf("%s delete %s: %d %s", d.name, path, m.Env.Code, m.Env.Message)
	}
}

// syncResult is what one NoteSync round told the device to do, keyed by path.
type syncResult struct {
	LastTime int64
	Actions  map[string]string
}

// sync runs one NoteSync round and pulls every queued page.
func (d *device) sync(lastTime int64, notes []note, delNotes []string) syncResult {
	d.t.Helper()
	ctx := randomHex(d.t, 8)
	items := make([]map[string]any, 0, len(notes))
	for _, n := range notes {
		items = append(items, n.checkItem())
	}
	dels := make([]map[string]any, 0, len(delNotes))
	for _, p := range delNotes {
		dels = append(dels, map[string]any{"path": p, "pathHash": util.EncodeHash32(p)})
	}
	d.send("NoteSync", map[string]any{
		"context": ctx, "vault": testVault, "lastTime": lastTime, "notes": items, "delNotes": dels,
	})
	end := d.expect("NoteSyncEnd")
	var counts struct {
		LastTime           int64 `json:"lastTime"`
		NeedUploadCount    int   `json:"needUploadCount"`
		NeedModifyCount    int   `json:"needModifyCount"`
		NeedSyncMtimeCount int   `json:"needSyncMtimeCount"`
		NeedDeleteCount    int   `json:"needDeleteCount"`
	}
	_ = json.Unmarshal(end.Env.Data, &counts)
	res := syncResult{LastTime: counts.LastTime, Actions: map[string]string{}}
	total := counts.NeedUploadCount + counts.NeedModifyCount + counts.NeedSyncMtimeCount + counts.NeedDeleteCount
	if total == 0 {
		return res
	}
	d.send("NoteSyncPageAck", map[string]any{"context": ctx, "vault": testVault, "pageIndex": -1})
	timeout := time.After(5 * time.Second)
	for len(res.Actions) < total {
		select {
		case m := <-d.inbox:
			if m.Env.Context != ctx {
				continue
			}
			switch m.Action {
			case "NoteSyncModify", "NoteSyncDelete", "NoteSyncNeedPush", "NoteSyncMtime":
				var p struct {
					Path string `json:"path"`
				}
				_ = json.Unmarshal(m.Env.Data, &p)
				res.Actions[p.Path] = m.Action
			}
		case <-timeout:
			d.t.Fatalf("%s: got %d of %d sync messages: %v", d.name, len(res.Actions), total, res.Actions)
		}
	}
	return res
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatalf("rand: %v", err)
	}
	return hex.EncodeToString(b)
}
