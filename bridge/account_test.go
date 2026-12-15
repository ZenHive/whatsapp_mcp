package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
)

func TestBridgeAccountArguments(t *testing.T) {
	t.Setenv("WHATSAPP_BRIDGE_PORT", "")
	primary, err := parseAccount(nil)
	if err != nil || primary.address() != ":8080" || primary.alias != "" {
		t.Fatalf("default: %+v, %v", primary, err)
	}
	t.Setenv("WHATSAPP_BRIDGE_PORT", "8099")
	legacy, err := parseAccount(nil)
	if err != nil || legacy.address() != ":8099" || legacy.alias != "" {
		t.Fatalf("legacy: %+v, %v", legacy, err)
	}
	for _, port := range []string{"1024", "8082", "65535"} {
		a, err := parseAccount([]string{"--account", port, "work_2-a"})
		if err != nil || a.address() != "127.0.0.1:"+port || a.alias != "work_2-a" {
			t.Fatalf("account %s: %+v, %v", port, a, err)
		}
	}
	for _, port := range []string{"1023", "8080", "65536", "08082", "+8082", "", "../8082"} {
		if _, err := parseAccount([]string{"--account", port, "work"}); err == nil {
			t.Errorf("accepted port %q", port)
		}
	}
	for _, alias := range []string{"", "primary", "2nd", "Work", "../work", "work\n", strings.Repeat("a", 33)} {
		if _, err := parseAccount([]string{"--account", "8082", alias}); err == nil {
			t.Errorf("accepted account %q", alias)
		}
	}
}

func TestBridgeAccountRegistration(t *testing.T) {
	root := t.TempDir()
	a := bridgeAccount{8082, "work"}
	for range 2 {
		dir, err := a.register(root)
		if err != nil || dir != filepath.Join(root, "8082") {
			t.Fatalf("registration: %s, %v", dir, err)
		}
	}
	for _, conflicting := range []bridgeAccount{{8082, "other"}, {8083, "work"}} {
		if _, err := conflicting.register(root); err == nil {
			t.Fatalf("accepted conflict: %+v", conflicting)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "8082", "account"))
	if err != nil || string(raw) != "work\n" {
		t.Fatalf("marker: %q, %v", raw, err)
	}
	other := bridgeAccount{8083, "other"}
	if dir, err := other.register(root); err != nil || dir != filepath.Join(root, "8083") {
		t.Fatalf("other account: %s, %v", dir, err)
	}
}

func TestBridgeAccountRejectUnlabelledStore(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "8082", "store"), 0700); err != nil {
		t.Fatal(err)
	}
	a := bridgeAccount{8082, "work"}
	if _, err := a.register(root); err == nil {
		t.Fatal("claimed an existing unlabelled store")
	}
}

func TestBridgeAccountHealth(t *testing.T) {
	for _, a := range []bridgeAccount{{8080, ""}, {8082, "work"}} {
		client := &whatsmeow.Client{Store: &store.Device{}}
		server := NewServer(client, nil, nil, a)
		response := httptest.NewRecorder()
		server.handleHealth(response, httptest.NewRequest("GET", "/api/health", nil))
		var got map[string]any
		if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if a.alias == "" {
			if len(got) != 1 || got["connected"] != false {
				t.Fatalf("legacy health: %v", got)
			}
		} else if got["account_port"] != float64(a.port) || got["account"] != a.alias {
			t.Fatalf("account health: %v", got)
		}
	}
}

func TestBridgeAccountStartup(t *testing.T) {
	mux := startupMux()
	request := func() int {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest("POST", "/api/send", nil))
		return response.Code
	}
	if status := request(); status != http.StatusServiceUnavailable {
		t.Fatalf("unpaired send returned %d", status)
	}
	writes := 0
	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writes++
		w.WriteHeader(http.StatusNoContent)
	})
	if status := request(); status != http.StatusNoContent || writes != 1 {
		t.Fatalf("paired send returned %d with %d writes", status, writes)
	}
}
