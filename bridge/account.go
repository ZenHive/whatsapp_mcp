package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

const accountRoot = "/data/whatsapp_mcp"

type bridgeAccount struct {
	port  int
	alias string
}

func parseAccount(args []string) (bridgeAccount, error) {
	if len(args) == 0 {
		return bridgeAccount{port: getAPIPort()}, nil
	}
	if len(args) != 3 || args[0] != "--account" {
		return bridgeAccount{}, errors.New("usage: whatsapp-bridge [--account PORT ALIAS]")
	}
	port, err := strconv.Atoi(args[1])
	if err != nil || strconv.Itoa(port) != args[1] || port < 1024 || port > 65535 || port == DefaultAPIPort {
		return bridgeAccount{}, errors.New("account port must be 1024..65535, excluding 8080, without leading zeros")
	}
	if args[2] == "primary" || !regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`).MatchString(args[2]) {
		return bridgeAccount{}, errors.New("account alias must match [a-z][a-z0-9_-]{0,31} and cannot be primary")
	}
	return bridgeAccount{port: port, alias: args[2]}, nil
}

func (a bridgeAccount) address() string {
	if a.alias != "" {
		return fmt.Sprintf("127.0.0.1:%d", a.port)
	}
	return fmt.Sprintf(":%d", a.port)
}

// register makes one permanent port-to-alias mapping visible to the MCP.
// Serialize discovery and creation across concurrent bridge launches.
func (a bridgeAccount) register(root string) (string, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	lock, err := os.Open(root)
	if err != nil {
		return "", err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return "", err
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return "", err
	}
	port := strconv.Itoa(a.port)
	dir := filepath.Join(root, port)
	registered := false
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, entry.Name(), "account"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		alias := strings.TrimSuffix(string(raw), "\n")
		if entry.Name() == port {
			if alias != a.alias {
				return "", fmt.Errorf("port %s already belongs to another account", port)
			}
			registered = true
		} else if alias == a.alias {
			return "", fmt.Errorf("account %q already uses port %s", a.alias, entry.Name())
		}
	}
	if registered {
		return dir, nil
	}
	// Atomically publish a complete mapping. Never claim a preexisting store.
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	marker, err := os.CreateTemp(dir, ".account-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(marker.Name())
	_, writeErr := marker.WriteString(a.alias + "\n")
	if err := errors.Join(writeErr, marker.Close()); err != nil {
		return "", err
	}
	return dir, os.Link(marker.Name(), filepath.Join(dir, "account"))
}
