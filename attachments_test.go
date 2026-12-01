package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const attachIssue = `{"key":"K-1","fields":{"summary":"С картинками","status":{"name":"Открыта"},"issuetype":{"name":"Задача"},
	"comment":{"total":0,"comments":[]},
	"attachment":[
		{"id":"12","filename":"spec.pdf","size":1300000,"mimeType":"application/pdf","created":"2026-11-02T10:00:00.000+0000"},
		{"id":"10","filename":"shot.png","size":2048,"mimeType":"image/png","created":"2026-11-01T10:00:00.000+0000"},
		{"id":"14","filename":"../../shot.png","size":5,"mimeType":"image/png","created":"2026-11-03T10:00:00.000+0000"}]}}`

func attachRoutes() routes {
	return routes{
		"GET /rest/api/2/issue/K-1":                {200, attachIssue},
		"GET /secure/attachment/10/shot.png":       {200, "PNGDATA"},
		"GET /secure/attachment/12/spec.pdf":       {200, "PDF"},
		"GET /secure/attachment/14/../../shot.png": {200, "EVIL!"},
	}
}

// tempCache уводит папку кэша ОС во временный каталог.
func tempCache(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", dir)
	t.Setenv("LocalAppData", dir)
	t.Setenv("HOME", dir)
	got, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestDownloadAll(t *testing.T) {
	fj := newFakeJira(t, attachRoutes())
	dir := t.TempDir()
	out, err := fj.run("download", "K-1", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	// по порядку добавления; одинаковые имена различаются ID; каталоги из имени отброшены
	want := filepath.Join(dir, "shot.png") + "\t2 КБ\n" + filepath.Join(dir, "spec.pdf") + "\t1,2 МБ\n" +
		filepath.Join(dir, "14-shot.png") + "\t5 Б\n"
	if out != want {
		t.Fatalf("out:\n%s\nwant:\n%s", out, want)
	}
	for name, body := range map[string]string{"shot.png": "PNGDATA", "spec.pdf": "PDF", "14-shot.png": "EVIL!"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(b) != body {
			t.Errorf("%s: %q, %v", name, b, err)
		}
	}
	for _, r := range fj.requests {
		if r.Auth != "Bearer "+fakeToken {
			t.Errorf("%s без токена", r.Path)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 3 {
		t.Fatalf("в каталоге %d файлов (временные остались?)", len(entries))
	}
}

func TestDownloadByNumberAndName(t *testing.T) {
	fj := newFakeJira(t, attachRoutes())
	cache := tempCache(t)
	out, err := fj.run("download", "K-1", "2", "shot.png")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, "jira-cli", "attachments", "K-1")
	if want := filepath.Join(dir, "spec.pdf") + "\t1,2 МБ\n" + filepath.Join(dir, "shot.png") + "\t2 КБ\n"; out != want {
		t.Fatalf("out:\n%s\nwant:\n%s", out, want)
	}
	if _, err := fj.run("download", "K-1", "nope.png"); err == nil || !strings.Contains(err.Error(), "1 shot.png, 2 spec.pdf") {
		t.Fatalf("неизвестное имя: %v", err)
	}
}

func TestDownloadNoAttachments(t *testing.T) {
	fj := newFakeJira(t, routes{"GET /rest/api/2/issue/K-2": {200, `{"key":"K-2","fields":{}}`}})
	if _, err := fj.run("download", "K-2"); err == nil || !strings.Contains(err.Error(), "нет вложений") {
		t.Fatalf("err = %v", err)
	}
}

func TestShowListsAttachments(t *testing.T) {
	fj := newFakeJira(t, attachRoutes())
	out, err := fj.run("show", "K-1")
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimRight(fj.srv.URL, "/")
	if want := "вложения (3, скачать — jira download K-1 N):\n1\tshot.png\t2 КБ\t" + base + "/secure/attachment/10/shot.png\n"; !strings.Contains(out, want) {
		t.Fatalf("нет %q:\n%s", want, out)
	}
	out, err = fj.run("show", "K-1", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Attachments []showAttachment }
	if err := json.Unmarshal([]byte(out), &got); err != nil || len(got.Attachments) != 3 ||
		got.Attachments[1] != (showAttachment{N: 2, Name: "spec.pdf", Size: 1300000, Mime: "application/pdf", URL: base + "/secure/attachment/12/spec.pdf"}) {
		t.Fatalf("attachments = %+v, %v", got.Attachments, err)
	}
}

func TestShowJSONAttachmentsEmptyArray(t *testing.T) {
	fj := newFakeJira(t, routes{"GET /rest/api/2/issue/K-2": {200, `{"key":"K-2","fields":{"summary":"x"}}`}})
	out, err := fj.run("show", "K-2", "--json")
	if err != nil || !strings.Contains(out, `"attachments":[]`) {
		t.Fatalf("out = %s, err = %v", out, err)
	}
}

func TestHumanSize(t *testing.T) {
	for n, want := range map[int64]string{0: "0 Б", 1023: "1023 Б", 1024: "1 КБ", 1536: "2 КБ", 1048576: "1 МБ", 3565158: "3,4 МБ"} {
		if got := humanSize(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

func TestViOpenAttachment(t *testing.T) {
	m, fj := newViTest(t, attachRoutes(), viScope{}, isOpen)
	cache := tempCache(t)
	var opened []string
	m.open = func(p string) error { opened = append(opened, p); return nil }
	press(m, ch('а')) // f в русской раскладке
	if m.picker == nil || len(m.picker.items) != 3 || m.picker.items[0].label != "shot.png" || m.picker.items[0].note != "2 КБ" {
		t.Fatalf("picker = %+v", m.picker)
	}
	press(m, ch('1'), key{name: keyEnter})
	want := filepath.Join(cache, "jira-cli", "attachments", "K-1", "shot.png")
	if len(opened) != 1 || opened[0] != want || m.status != "открыто: "+want {
		t.Fatalf("opened = %v, status = %q", opened, m.status)
	}
	// уже скачанное того же размера — без нового скачивания
	if err := os.WriteFile(want, []byte(strings.Repeat("x", 2048)), 0o600); err != nil {
		t.Fatal(err)
	}
	n := len(fj.requests)
	press(m, ch('f'), key{name: keyEnter})
	if len(opened) != 2 || len(fj.requests) != n+1 { // +1 — список вложений
		t.Fatalf("opened = %v, requests %d → %d", opened, n, len(fj.requests))
	}
}

func TestViNoAttachments(t *testing.T) {
	m, _ := newViTest(t, routes{"GET /rest/api/2/issue/K-1": {200, `{"key":"K-1","fields":{}}`}}, viScope{}, isOpen)
	press(m, ch('f'))
	if m.picker != nil || m.status != "у K-1 нет вложений" {
		t.Fatalf("picker = %v, status = %q", m.picker, m.status)
	}
}
