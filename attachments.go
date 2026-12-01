package main

// Вложения задач (поле attachment): список в show и jira vi, скачивание — jira download и f в jira vi.
// Файл скачивается с токеном по адресу /secure/attachment/ID/ИМЯ относительно адреса Jira:
// ссылке content из ответа токен не доверяется — её хост может отличаться от адреса Jira.

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Attachment — вложение задачи.
type Attachment struct {
	ID       string `json:"id"`
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	MimeType string `json:"mimeType"`
	Created  string `json:"created"`
}

// showAttachment — вложение в выводе show: номер — тот, что принимает jira download.
type showAttachment struct {
	N    int    `json:"n"`
	Name string `json:"name"`
	Size int64  `json:"size"`
	Mime string `json:"mime"`
	URL  string `json:"url"` // открывается в браузере, где вы вошли в Jira
}

// sortedAttachments — вложения в порядке добавления: номера в show и download совпадают.
func sortedAttachments(as []Attachment) []Attachment {
	out := append([]Attachment(nil), as...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		a, _ := strconv.Atoi(out[i].ID)
		b, _ := strconv.Atoi(out[j].ID)
		return a < b
	})
	return out
}

func attachmentPath(a Attachment) string {
	return "/secure/attachment/" + url.PathEscape(a.ID) + "/" + url.PathEscape(a.Filename)
}

func showAttachments(base string, as []Attachment) []showAttachment {
	out := make([]showAttachment, 0, len(as))
	for i, a := range sortedAttachments(as) {
		out = append(out, showAttachment{N: i + 1, Name: a.Filename, Size: a.Size, Mime: a.MimeType, URL: base + attachmentPath(a)})
	}
	return out
}

func (a showAttachment) image() bool { return strings.HasPrefix(a.Mime, "image/") }

// humanSize — размер файла: 512 Б, 120 КБ, 3,4 МБ.
func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d Б", n)
	case n < 1024*1024:
		return fmt.Sprintf("%d КБ", (n+512)/1024)
	}
	s := strconv.FormatFloat(float64(n)/(1024*1024), 'f', 1, 64)
	return strings.Replace(strings.TrimSuffix(s, ".0"), ".", ",", 1) + " МБ"
}

// attachments — вложения задачи по порядку.
func (c *Client) attachments(key string) ([]Attachment, error) {
	is, err := c.getIssue(key, "attachment")
	if err != nil {
		return nil, err
	}
	return sortedAttachments(is.Fields.Attachment), nil
}

// safeFileName — имя файла вложения без каталогов, управляющих и запрещённых в Windows символов.
func safeFileName(a Attachment) string {
	name := filepath.Base(strings.ReplaceAll(stripControls(a.Filename), "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		name = "attachment-" + a.ID
	}
	return name
}

// downloadTimeout — на скачивание больше времени, чем на запрос к API: файлы бывают большими.
const downloadTimeout = 5 * time.Minute

// download скачивает вложение в каталог dir под именем name; возвращает путь файла.
// Пишется во временный файл и переименовывается: прерванное скачивание не оставит обрезанный файл.
func (c *Client) download(a Attachment, dir, name string) (string, error) {
	req, err := http.NewRequest("GET", c.base+attachmentPath(a), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	hc := *c.http
	hc.Timeout = downloadTimeout
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("сеть: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		return "", fmt.Errorf("%s: %w", a.Filename, apiError(resp.StatusCode, data))
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := io.Copy(tmp, resp.Body); err != nil {
		tmp.Close()
		return "", fmt.Errorf("%s: %w", a.Filename, err)
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	return path, nil
}

// attachmentsDir — куда скачивать вложения задачи по умолчанию: папка кэша ОС
// (macOS: ~/Library/Caches/jira-cli, Linux: ~/.cache/jira-cli, Windows: %LocalAppData%\jira-cli).
func attachmentsDir(key string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("папка кэша не найдена (укажите --dir): %w", err)
	}
	return filepath.Join(dir, "jira-cli", "attachments", safeFileName(Attachment{Filename: key, ID: "issue"})), nil
}

// fileNames — имена файлов для вложений: совпадающие имена различаются ID вложения.
func fileNames(as []Attachment) []string {
	seen := map[string]bool{}
	out := make([]string, len(as))
	for i, a := range as {
		name := safeFileName(a)
		if seen[strings.ToLower(name)] {
			name = a.ID + "-" + name
		}
		seen[strings.ToLower(name)] = true
		out[i] = name
	}
	return out
}

// pickAttachments — вложения по именам или номерам (как в show); без них — все.
func pickAttachments(key string, all []Attachment, refs []string) ([]Attachment, []string, error) {
	if len(all) == 0 {
		return nil, nil, fmt.Errorf("у %s нет вложений", key)
	}
	names := fileNames(all)
	if len(refs) == 0 {
		return all, names, nil
	}
	var as []Attachment
	var ns []string
	for _, ref := range refs {
		i := -1
		if n, err := strconv.Atoi(ref); err == nil && n >= 1 && n <= len(all) {
			i = n - 1
		} else {
			for j, a := range all {
				if a.Filename == ref {
					i = j
					break
				}
			}
		}
		if i < 0 {
			var list []string
			for j, a := range all {
				list = append(list, fmt.Sprintf("%d %s", j+1, oneLine(a.Filename)))
			}
			return nil, nil, fmt.Errorf("у %s нет вложения %q; есть: %s", key, ref, strings.Join(list, ", "))
		}
		as, ns = append(as, all[i]), append(ns, names[i])
	}
	return as, ns, nil
}

func cmdDownload(c *Client, a Args) (result, error) {
	key, refs := a.arg(0), a.pos[1:]
	dir := a.get("dir")
	if a.has("dir") && strings.TrimSpace(dir) == "" {
		return nil, errors.New("--dir: пустой путь")
	}
	all, err := c.attachments(key)
	if err != nil {
		return nil, err
	}
	as, names, err := pickAttachments(key, all, refs)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		if dir, err = attachmentsDir(key); err != nil {
			return nil, err
		}
	}
	var b strings.Builder
	for i, at := range as {
		path, err := c.download(at, dir, names[i])
		if err != nil {
			return message(b.String()), err
		}
		fmt.Fprintf(&b, "%s\t%s\n", path, humanSize(at.Size))
	}
	return message(b.String()), nil
}
