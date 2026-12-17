// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package connect

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"kive/bucket"
	"kive/certs"
	"kive/data"
	"kive/kv"
	"kive/livecat"
	"kive/store"
	"kive/workspace"
)

// SnippetTab is one rendered client string.
type SnippetTab struct {
	Title   string `json:"title"`
	Content string `json:"content"`
}

// Card is one resolved connect entry for API, CLI, and UI.
type Card struct {
	Job           string       `json:"job"`
	Entry         string       `json:"entry"`
	Title         string       `json:"title"`
	Role          string       `json:"role"`
	PortName      string       `json:"port_name"`
	Port          int          `json:"port,omitempty"`
	TLS           string       `json:"tls"`
	ClientCert    bool         `json:"client_cert"`
	User          string       `json:"user,omitempty"`
	PasswordMask  string       `json:"password_mask,omitempty"`
	TokenMask     string       `json:"token_mask,omitempty"`
	PasswordNS    string       `json:"password_namespace,omitempty"`
	PasswordKey   string       `json:"password_key,omitempty"`
	TokenNS       string       `json:"token_namespace,omitempty"`
	TokenKey      string       `json:"token_key,omitempty"`
	Reachable     string       `json:"reachable"`
	ReachableHint string       `json:"reachable_hint,omitempty"`
	Endpoints     []string     `json:"endpoints,omitempty"`
	Endpoint      string       `json:"endpoint,omitempty"`
	Listening     int          `json:"listening"`
	Expected      int          `json:"expected"`
	Note          string       `json:"note,omitempty"`
	Snippets      []SnippetTab `json:"snippets,omitempty"`
}

// AppInfo describes one declared application certificate.
type AppInfo struct {
	Name     string `json:"name"`
	Built    bool   `json:"built"`
	DaysLeft int    `json:"days_left,omitempty"`
	Expiring bool   `json:"expiring,omitempty"`
}

// Catalog bundles connect cards and app metadata.
type Catalog struct {
	Apps  []AppInfo `json:"apps"`
	Cards []Card    `json:"cards"`
}

type listener struct {
	Job      string
	PortName string
	Port     int
	WorkerIP string
	Endpoint string
}

// List builds connect cards from live manifests and listener catalog rows.
func List(tx store.Tx, jobsFilter []string) (Catalog, error) {
	jobs, err := data.GetAllAllocatedJobs(tx)
	if err != nil {
		return Catalog{}, err
	}
	sort.Strings(jobs)
	apps, err := listApps(tx)
	if err != nil {
		return Catalog{}, err
	}
	listeners, err := listListeners(tx)
	if err != nil {
		return Catalog{}, err
	}
	cards := make([]Card, 0)
	for _, jobName := range jobs {
		if len(jobsFilter) > 0 && !containsFold(jobsFilter, jobName) {
			continue
		}
		manifest, err := data.JobManifest(jobName)
		if err != nil {
			if errors.Is(err, bucket.ErrInvalidJob) && strings.Contains(err.Error(), "job.conf not found") {
				continue
			}
			return Catalog{}, err
		}
		if len(manifest.Connect) == 0 {
			continue
		}
		ids := make([]string, 0, len(manifest.Connect))
		for id := range manifest.Connect {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			entry := manifest.Connect[id]
			active, err := entryActiveForRole(tx, jobName, entry)
			if err != nil {
				return Catalog{}, err
			}
			if !active {
				continue
			}
			card, err := resolveCard(tx, jobName, id, entry, manifest, listeners)
			if err != nil {
				return Catalog{}, err
			}
			cards = append(cards, card)
		}
	}
	return Catalog{Apps: apps, Cards: cards}, nil
}

func listApps(tx store.Tx) ([]AppInfo, error) {
	declared, err := workspace.LoadAppsConf()
	if err != nil {
		return nil, err
	}
	out := make([]AppInfo, 0, len(declared))
	renewalBuffer := 0
	if len(declared) > 0 {
		settings, err := bucket.LoadBucketSettings()
		if err != nil {
			return nil, err
		}
		renewalBuffer = settings.CertsRenewalBuffer
	}
	now := time.Now()
	for _, app := range declared {
		info := AppInfo{Name: app.Name}
		ns := fmt.Sprintf("kive/app/%s", app.Name)
		row, ok, err := tx.GetLatestKV(ns, "certs/client.crt")
		if err != nil {
			return nil, err
		}
		if ok && row.Deleted == 0 {
			info.Built = true
			if notAfter, ok := certNotAfter(row.Value); ok {
				info.DaysLeft = int(notAfter.Sub(now).Hours() / 24)
				info.Expiring = certs.CertNeedsRenewal(notAfter, renewalBuffer, now)
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func listListeners(tx store.Tx) ([]listener, error) {
	portRows, err := tx.ListPorts()
	if err != nil {
		return nil, err
	}
	type portRow struct {
		job, name string
		port      int
	}
	ports := make([]portRow, 0, len(portRows))
	for _, jp := range portRows {
		job, err := tx.LookupNaturalKey(data.PublicIDKindJob, jp.JobID)
		if err != nil {
			return nil, err
		}
		if job == "" {
			continue
		}
		ports = append(ports, portRow{job: job, name: jp.Name, port: jp.Port})
	}
	allocs, err := livecat.ListAllocations(tx)
	if err != nil {
		return nil, err
	}
	out := make([]listener, 0)
	for _, a := range allocs {
		if a.Removed != 0 || a.Disabled != 0 {
			continue
		}
		for _, p := range ports {
			if p.job != a.Job {
				continue
			}
			out = append(out, listener{
				Job: a.Job, PortName: p.name, Port: p.port,
				WorkerIP: a.WorkerIP, Endpoint: fmt.Sprintf("%s:%d", a.WorkerIP, p.port),
			})
		}
	}
	return out, nil
}

func certNotAfter(pemValue string) (time.Time, bool) {
	block, _ := pem.Decode([]byte(pemValue))
	if block == nil {
		return time.Time{}, false
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return time.Time{}, false
	}
	return cert.NotAfter, true
}

func resolveCard(tx store.Tx, jobName, entryID string, entry workspace.ConnectEntry, manifest workspace.Manifest, listeners []listener) (Card, error) {
	card := Card{
		Job: jobName, Entry: entryID, Title: entry.Title, Role: entry.Role,
		PortName: entry.Port, TLS: entry.TLS, ClientCert: entry.ClientCert,
		User: entry.User, Reachable: entry.Reachable, Note: entry.Note,
	}
	if card.Role == "" {
		card.Role = "primary"
	}
	portNum := 0
	if _, ok := manifest.Resources.Ports[entry.Port]; ok {
		// Resolved port number comes from deployed listeners when present.
		for _, l := range listeners {
			if l.Job == jobName && l.PortName == entry.Port {
				portNum = l.Port
				break
			}
		}
	}
	card.Port = portNum
	matches := make([]listener, 0)
	for _, l := range listeners {
		if l.Job == jobName && l.PortName == entry.Port {
			matches = append(matches, l)
		}
	}
	card.Listening = len(matches)
	card.Expected = len(matches)
	eps := make([]string, 0, len(matches))
	for _, m := range matches {
		eps = append(eps, m.Endpoint)
	}
	card.ReachableHint = reachableHint(tx, entry.Reachable, jobName)
	endpoint, endpoints, err := formatEndpoints(tx, jobName, entry.Endpoint, eps)
	if err != nil {
		return card, err
	}
	card.Endpoint = endpoint
	card.Endpoints = endpoints
	if entry.UserSecret != "" {
		if user, err := lookupSecret(tx, jobName, entry.UserSecret, true); err == nil {
			card.User = user
		}
	}
	if entry.PasswordSecret != "" {
		secretJob := secretOwner(tx, jobName, entry.PasswordSecretJob)
		mask, err := lookupSecret(tx, secretJob, entry.PasswordSecret, false)
		if err == nil {
			card.PasswordMask = mask
			card.PasswordNS = fmt.Sprintf("secrets/job/%s", secretJob)
			card.PasswordKey = entry.PasswordSecret
		}
	}
	if entry.TokenSecret != "" {
		secretJob := secretOwner(tx, jobName, entry.TokenSecretJob)
		mask, err := lookupSecret(tx, secretJob, entry.TokenSecret, false)
		if err == nil {
			card.TokenMask = mask
			card.TokenNS = fmt.Sprintf("secrets/job/%s", secretJob)
			card.TokenKey = entry.TokenSecret
		}
	}
	card.Snippets, err = renderSnippets(jobName, entry.Snippets, snippetVars{
		Endpoint: endpoint, Endpoints: strings.Join(endpoints, ","), Host: endpointHost(endpoint),
		Port: fmt.Sprintf("%d", portNum), User: card.User,
		Password: "<password>", CA: "ca-trust.crt",
		Cert: "<app>.crt", Key: "<app>.key", PEM: "<app>.pem",
	})
	return card, err
}

type snippetVars struct {
	Endpoint, Endpoints, Host, Port, User, Password, CA, Cert, Key, PEM string
}

// endpointHost strips the port from host:port; join-mode lists keep only the first host.
func endpointHost(endpoint string) string {
	first, _, _ := strings.Cut(endpoint, ",")
	if host, _, err := net.SplitHostPort(first); err == nil {
		return host
	}
	return first
}

func renderSnippets(jobName string, files []string, vars snippetVars) ([]SnippetTab, error) {
	out := make([]SnippetTab, 0)
	for _, rel := range files {
		rel = strings.TrimSpace(rel)
		if rel == "" {
			continue
		}
		full := path.Join(jobName, rel)
		raw, err := data.GetJobFileContent(nil, full)
		if err != nil {
			if errorsIsNotFound(err) {
				continue
			}
			return nil, err
		}
		tabs := parseSnippetMarkdown(raw, vars)
		out = append(out, tabs...)
	}
	return out, nil
}

func errorsIsNotFound(err error) bool {
	return os.IsNotExist(err) || errors.Is(err, bucket.ErrNotFound)
}

func parseSnippetMarkdown(raw string, vars snippetVars) []SnippetTab {
	lines := strings.Split(raw, "\n")
	out := make([]SnippetTab, 0)
	var title string
	var buf strings.Builder
	inFence := false
	for _, line := range lines {
		if strings.HasPrefix(line, "### ") {
			if title != "" && buf.Len() > 0 {
				out = append(out, SnippetTab{Title: title, Content: replaceSnippetVars(strings.TrimSpace(buf.String()), vars)})
			}
			title = strings.TrimSpace(strings.TrimPrefix(line, "### "))
			buf.Reset()
			inFence = false
			continue
		}
		if strings.HasPrefix(line, "```") {
			inFence = !inFence
			if inFence {
				continue
			}
			continue
		}
		if inFence {
			buf.WriteString(line)
			buf.WriteByte('\n')
		}
	}
	if title != "" && buf.Len() > 0 {
		out = append(out, SnippetTab{Title: title, Content: replaceSnippetVars(strings.TrimSpace(buf.String()), vars)})
	}
	return out
}

func replaceSnippetVars(s string, vars snippetVars) string {
	r := strings.NewReplacer(
		"{{endpoint}}", vars.Endpoint,
		"{{endpoints}}", vars.Endpoints,
		"{{host}}", vars.Host,
		"{{port}}", vars.Port,
		"{{user}}", vars.User,
		"{{password}}", vars.Password,
		"{{ca}}", vars.CA,
		"{{cert}}", vars.Cert,
		"{{key}}", vars.Key,
		"{{pem}}", vars.PEM,
	)
	return r.Replace(s)
}

func formatEndpoints(tx store.Tx, jobName, mode string, eps []string) (primary string, all []string, err error) {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		mode = "each"
	}
	all = append([]string(nil), eps...)
	sort.Strings(all)
	if strings.HasPrefix(mode, "setting:") {
		setting := strings.TrimPrefix(mode, "setting:")
		val, _ := jobSetting(tx, jobName, setting)
		if val != "" {
			port := ""
			if len(eps) > 0 {
				if i := strings.LastIndex(eps[0], ":"); i >= 0 {
					port = eps[0][i+1:]
				}
			}
			if port != "" {
				return val + ":" + port, []string{val + ":" + port}, nil
			}
			return val, []string{val}, nil
		}
	}
	if mode == "join" && len(all) > 0 {
		return strings.Join(all, ","), all, nil
	}
	if len(all) > 0 {
		return all[0], all, nil
	}
	return "", all, nil
}

// latestKV reads the newest live row straight from tx; the process-wide kv
// session store is not initialized for cat, server, or MCP callers.
func latestKV(tx store.Tx, namespace, key string) (string, error) {
	row, ok, err := tx.GetLatestKV(namespace, key)
	if err != nil {
		return "", err
	}
	if !ok || row.Deleted != 0 {
		return "", bucket.NotFoundError(namespace + "/" + key)
	}
	return row.Value, nil
}

// entryActiveForRole applies alloc_roles like hook roles: no list means every
// role; otherwise the job's role setting must match one entry.
func entryActiveForRole(tx store.Tx, jobName string, entry workspace.ConnectEntry) (bool, error) {
	if len(entry.AllocRoles) == 0 {
		return true, nil
	}
	role, err := jobSetting(tx, jobName, "role")
	if err != nil && !errors.Is(err, bucket.ErrNotFound) {
		return false, err
	}
	if role == "" {
		return false, nil
	}
	for _, allowed := range entry.AllocRoles {
		if strings.TrimSpace(allowed) == role {
			return true, nil
		}
	}
	return false, nil
}

func jobSetting(tx store.Tx, jobName, key string) (string, error) {
	val, err := latestKV(tx, fmt.Sprintf("vars/bucket/job/%s", jobName), key)
	return strings.TrimSpace(val), err
}

// secretOwner resolves the job holding a secret: settingKey names a job setting
// (e.g. postgres_job) whose value is the owning job.
func secretOwner(tx store.Tx, jobName, settingKey string) string {
	if settingKey == "" {
		return jobName
	}
	if owner, err := jobSetting(tx, jobName, settingKey); err == nil && owner != "" {
		return owner
	}
	return jobName
}

func lookupSecret(tx store.Tx, jobName, key string, reveal bool) (string, error) {
	val, err := latestKV(tx, fmt.Sprintf("secrets/job/%s", jobName), key)
	if err != nil {
		return "", err
	}
	if kv.IsEncryptedValue(val) {
		if !reveal {
			return "••••••••", nil
		}
		return kv.DecryptStoredValue(val)
	}
	if !reveal && val != "" {
		return "••••••••", nil
	}
	return val, nil
}

func reachableHint(tx store.Tx, mode, jobName string) string {
	mode = strings.TrimSpace(mode)
	switch mode {
	case "", "any":
		return "Any host with a bucket-CA client certificate"
	case "workers":
		return "Bucket worker IPs only"
	}
	if strings.HasPrefix(mode, "setting:") {
		key := strings.TrimPrefix(mode, "setting:")
		val, err := jobSetting(tx, jobName, key)
		if err != nil || val == "" {
			return fmt.Sprintf("Hosts allowed by [%s] %s", jobName, key)
		}
		return fmt.Sprintf("Allowed: %s", val)
	}
	return mode
}

func containsFold(list []string, name string) bool {
	for _, item := range list {
		if strings.EqualFold(strings.TrimSpace(item), name) {
			return true
		}
	}
	return false
}

// FillAppSnippetVars rewrites snippet placeholders for a chosen app name.
func FillAppSnippetVars(catalog Catalog, appName string) Catalog {
	if strings.TrimSpace(appName) == "" {
		return catalog
	}
	out := catalog
	out.Cards = make([]Card, len(catalog.Cards))
	for i, c := range catalog.Cards {
		card := c
		card.Snippets = make([]SnippetTab, len(c.Snippets))
		for j, tab := range c.Snippets {
			tab.Content = strings.ReplaceAll(tab.Content, "<app>", appName)
			card.Snippets[j] = tab
		}
		out.Cards[i] = card
	}
	return out
}
