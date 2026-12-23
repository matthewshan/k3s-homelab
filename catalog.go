package main

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// Mojang publishes the Bedrock command tree for every release in
// github.com/Mojang/bedrock-samples (metadata/command_modules). It is
// downloaded at runtime and refreshed daily, so it follows new releases.
const (
	defaultCommandsURL = "https://raw.githubusercontent.com/Mojang/bedrock-samples/main/metadata/command_modules/mojang-commands.json"
	defaultVersionURL  = "https://raw.githubusercontent.com/Mojang/bedrock-samples/main/version.json"
	catalogRefresh     = 24 * time.Hour
	catalogRetry       = 5 * time.Minute
	maxCatalogBytes    = 16 << 20
)

// Compact form sent to the browser.
type catParam struct {
	Name     string `json:"n"`
	Type     string `json:"t"`
	Optional bool   `json:"o,omitempty"`
}

type catCommand struct {
	Name        string       `json:"n"`
	Aliases     []string     `json:"a,omitempty"`
	Description string       `json:"d,omitempty"`
	Overloads   [][]catParam `json:"o"`
}

type catalogData struct {
	Version  string              `json:"version"`
	Commands []catCommand        `json:"commands"`
	Enums    map[string][]string `json:"enums"`
}

// Mojang's format.
type mojangCommands struct {
	Enums []struct {
		Name   string `json:"name"`
		Values []struct {
			Value string `json:"value"`
		} `json:"values"`
	} `json:"command_enums"`
	Commands []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Aliases     []struct {
			Name string `json:"name"`
		} `json:"aliases"`
		Overloads []struct {
			Params []struct {
				Name     string `json:"name"`
				Optional bool   `json:"is_optional"`
				Type     struct {
					Name string `json:"name"`
				} `json:"type"`
			} `json:"params"`
		} `json:"overloads"`
	} `json:"commands"`
}

func convertMojang(raw []byte, version string) (*catalogData, error) {
	var m mojangCommands
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if len(m.Commands) == 0 {
		return nil, fmt.Errorf("no commands in catalog")
	}
	used := map[string]bool{}
	out := &catalogData{Version: version, Enums: map[string][]string{}}
	for _, c := range m.Commands {
		cc := catCommand{Name: c.Name, Description: c.Description}
		for _, a := range c.Aliases {
			cc.Aliases = append(cc.Aliases, a.Name)
		}
		for _, o := range c.Overloads {
			ps := []catParam{}
			for _, p := range o.Params {
				ps = append(ps, catParam{Name: p.Name, Type: p.Type.Name, Optional: p.Optional})
				used[p.Type.Name] = true
			}
			cc.Overloads = append(cc.Overloads, ps)
		}
		out.Commands = append(out.Commands, cc)
	}
	sort.Slice(out.Commands, func(i, j int) bool { return out.Commands[i].Name < out.Commands[j].Name })
	for _, e := range m.Enums {
		// Parameter types are the enum names in upper case.
		key := strings.ToUpper(e.Name)
		if !used[key] {
			continue
		}
		vals := make([]string, 0, len(e.Values))
		for _, v := range e.Values {
			vals = append(vals, v.Value)
		}
		out.Enums[key] = dedupeNamespaced(append(out.Enums[key], vals...))
	}
	return out, nil
}

// dedupeNamespaced drops "x" when "minecraft:x" is also present; the browser
// matches typed text against the part after the namespace as well.
func dedupeNamespaced(vals []string) []string {
	set := map[string]bool{}
	for _, v := range vals {
		set[v] = true
	}
	out := make([]string, 0, len(set))
	seen := map[string]bool{}
	for _, v := range vals {
		if seen[v] {
			continue
		}
		seen[v] = true
		if !strings.Contains(v, ":") && set["minecraft:"+v] {
			continue
		}
		out = append(out, v)
	}
	return out
}

// Catalog holds the current base catalog and per-server variants with add-on
// identifiers merged in, pre-encoded and gzipped.
type Catalog struct {
	log         *slog.Logger
	commandsURL string
	versionURL  string
	client      *http.Client

	mu      sync.RWMutex
	base    *catalogData
	loaded  time.Time
	encoded map[string]*encodedCatalog // by server id
	servers []ServerConfig
}

type encodedCatalog struct {
	gz   []byte
	etag string
}

func NewCatalog(log *slog.Logger, servers []ServerConfig) *Catalog {
	c := &Catalog{
		log:         log.With("component", "catalog"),
		commandsURL: envOr("COMMANDS_URL", defaultCommandsURL),
		versionURL:  envOr("VERSION_URL", defaultVersionURL),
		client:      &http.Client{Timeout: 60 * time.Second},
		encoded:     map[string]*encodedCatalog{},
		servers:     servers,
	}
	return c
}

func (c *Catalog) Run(ctx context.Context) {
	for {
		next := catalogRefresh
		if err := c.refresh(ctx); err != nil {
			c.log.Warn("catalog download failed", "err", err)
			next = catalogRetry
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(next):
		}
	}
}

func (c *Catalog) fetch(ctx context.Context, url string) ([]byte, error) {
	if strings.HasPrefix(url, "file://") {
		return os.ReadFile(strings.TrimPrefix(url, "file://"))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "minecraft-console")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: %s", url, resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxCatalogBytes))
}

func (c *Catalog) refresh(ctx context.Context) error {
	raw, err := c.fetch(ctx, c.commandsURL)
	if err != nil {
		return err
	}
	version := "unknown"
	if v, err := c.fetch(ctx, c.versionURL); err == nil {
		var vj struct {
			Latest struct {
				Version string `json:"version"`
			} `json:"latest"`
		}
		if json.Unmarshal(v, &vj) == nil && vj.Latest.Version != "" {
			version = vj.Latest.Version
		}
	}
	data, err := convertMojang(raw, version)
	if err != nil {
		return err
	}
	encoded := map[string]*encodedCatalog{}
	for i := range c.servers {
		s := &c.servers[i]
		merged := withExtras(data, readExtraIDs(s, c.log))
		enc, err := encodeCatalog(merged)
		if err != nil {
			return err
		}
		encoded[s.ID] = enc
	}
	c.mu.Lock()
	c.base, c.loaded, c.encoded = data, time.Now(), encoded
	c.mu.Unlock()
	c.log.Info("catalog loaded", "version", version, "commands", len(data.Commands))
	return nil
}

// readExtraIDs reads "item <id>" / "block <id>" lines.
func readExtraIDs(s *ServerConfig, log *slog.Logger) map[string][]string {
	extras := map[string][]string{}
	if s.ExtraIDsFile == "" {
		return extras
	}
	f, err := os.Open(s.ExtraIDsFile)
	if err != nil {
		log.Warn("cannot read extra ids", "server", s.ID, "err", err)
		return extras
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kind, id, ok := strings.Cut(line, " ")
		id = strings.TrimSpace(id)
		if !ok || id == "" {
			continue
		}
		switch kind {
		case "item":
			extras["ITEM"] = append(extras["ITEM"], id)
		case "block":
			// Blocks can be placed and, as items, given.
			extras["BLOCK"] = append(extras["BLOCK"], id)
			extras["ITEM"] = append(extras["ITEM"], id)
		}
	}
	return extras
}

func withExtras(base *catalogData, extras map[string][]string) *catalogData {
	if len(extras) == 0 {
		return base
	}
	cp := *base
	cp.Enums = make(map[string][]string, len(base.Enums))
	for k, v := range base.Enums {
		cp.Enums[k] = v
	}
	for k, v := range extras {
		cp.Enums[k] = dedupeNamespaced(append(append([]string(nil), cp.Enums[k]...), v...))
	}
	return &cp
}

func encodeCatalog(d *catalogData) (*encodedCatalog, error) {
	raw, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	zw.Write(raw)
	zw.Close()
	sum := sha256.Sum256(raw)
	return &encodedCatalog{gz: buf.Bytes(), etag: `"` + hex.EncodeToString(sum[:8]) + `"`}, nil
}

func (c *Catalog) Get(serverID string) (*encodedCatalog, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.encoded[serverID]
	return e, ok
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
