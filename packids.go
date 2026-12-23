package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// packIDs prints the custom item and block identifiers defined by Bedrock
// behavior packs, as "item <id>" / "block <id>" lines for extraIdsFile.
// Arguments are directories, .mcpack/.mcaddon/.zip files, or a mix; nested
// .mcpack files inside an .mcaddon are read too. Only identifiers are
// printed, never pack content.
func packIDs(args []string, w io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: minecraft-console pack-ids <pack dir or .mcpack/.mcaddon/.zip>...")
	}
	ids := map[string]bool{}
	for _, a := range args {
		st, err := os.Stat(a)
		if err != nil {
			return err
		}
		if st.IsDir() {
			err = filepath.WalkDir(a, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				return visitPackFile(p, func() ([]byte, error) { return os.ReadFile(p) }, ids)
			})
		} else {
			err = visitPackFile(a, func() ([]byte, error) { return os.ReadFile(a) }, ids)
		}
		if err != nil {
			return err
		}
	}
	lines := make([]string, 0, len(ids))
	for l := range ids {
		lines = append(lines, l)
	}
	sort.Strings(lines)
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	return nil
}

func isArchive(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mcpack", ".mcaddon", ".zip":
		return true
	}
	return false
}

func visitPackFile(name string, read func() ([]byte, error), ids map[string]bool) error {
	if isArchive(name) {
		raw, err := read()
		if err != nil {
			return err
		}
		zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		for _, f := range zr.File {
			if f.FileInfo().IsDir() {
				continue
			}
			f := f
			err := visitPackFile(f.Name, func() ([]byte, error) {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(io.LimitReader(rc, 64<<20))
			}, ids)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		return nil
	}
	if !strings.EqualFold(filepath.Ext(name), ".json") {
		return nil
	}
	p := "/" + filepath.ToSlash(name)
	isItem := strings.Contains(p, "/items/")
	isBlock := strings.Contains(p, "/blocks/")
	if !isItem && !isBlock {
		return nil
	}
	raw, err := read()
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(stripJSONComments(raw), &doc) != nil {
		return nil // resource-pack or malformed files: not definitions
	}
	for key, kind := range map[string]string{"minecraft:item": "item", "minecraft:block": "block"} {
		body, ok := doc[key]
		if !ok {
			continue
		}
		var def struct {
			Description struct {
				Identifier         string `json:"identifier"`
				IsHiddenInCommands bool   `json:"is_hidden_in_commands"`
			} `json:"description"`
		}
		if json.Unmarshal(body, &def) != nil {
			continue
		}
		id := def.Description.Identifier
		if id == "" || def.Description.IsHiddenInCommands || strings.HasPrefix(id, "minecraft:") {
			continue
		}
		ids[kind+" "+id] = true
	}
	return nil
}

// stripJSONComments removes // and /* */ comments outside strings; Bedrock
// pack JSON allows them. Also drops a UTF-8 BOM.
func stripJSONComments(in []byte) []byte {
	in = bytes.TrimPrefix(in, []byte("\xef\xbb\xbf"))
	out := make([]byte, 0, len(in))
	inStr, esc := false, false
	for i := 0; i < len(in); i++ {
		c := in[i]
		if inStr {
			out = append(out, c)
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out = append(out, c)
			continue
		}
		if c == '/' && i+1 < len(in) {
			if in[i+1] == '/' {
				for i < len(in) && in[i] != '\n' {
					i++
				}
				out = append(out, '\n')
				continue
			}
			if in[i+1] == '*' {
				i += 2
				for i+1 < len(in) && !(in[i] == '*' && in[i+1] == '/') {
					i++
				}
				i++
				continue
			}
		}
		out = append(out, c)
	}
	return out
}
