package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"unicode"
)

const defaultConfigFile = "git_searcher.json"

type config struct {
	Computer    string   `json:"computer"` // the host name if empty
	Directories []string `json:"directories"`
	Exclude     []string `json:"exclude"`
}

// loadConfig reads the given file, or the default one if path is empty. Only
// the default file may be missing.
func loadConfig(path string) (config, error) {
	var cfg config
	name := path
	if name == "" {
		name = defaultConfigFile
	}
	file, err := os.Open(name)
	if path == "" && errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields() // report typos instead of ignoring them
	if err := decoder.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("invalid config %s: %w", name, err)
	}
	return cfg, nil
}

func (c config) computerName() (string, error) {
	if name := strings.TrimSpace(c.Computer); name != "" {
		return name, nil
	}
	name, err := os.Hostname()
	if err != nil {
		return "", fmt.Errorf("set \"computer\" in %s: %w", defaultConfigFile, err)
	}
	return name, nil
}

func fileNamePart(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.", r) {
			return r
		}
		return '_'
	}, s)
}
