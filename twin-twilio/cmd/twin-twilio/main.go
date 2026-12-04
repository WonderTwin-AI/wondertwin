// twin-twilio is a WonderTwin twin that simulates the Twilio SMS API.
// It captures CreateMessage calls and provides admin endpoints
// for inspecting messages and extracting OTP codes.
//
// SDK compatibility target: github.com/twilio/twilio-go
// Integration method: Override base URL
package main

import (
	"log"
	"os"

	"github.com/wondertwin-ai/wondertwin/twin-twilio/internal/api"
	"github.com/wondertwin-ai/wondertwin/twin-twilio/internal/store"
	"github.com/wondertwin-ai/wondertwin/twinkit/admin"
	"github.com/wondertwin-ai/wondertwin/twinkit/twincore"
)

func main() {
	cfg := twincore.ParseFlags("twin-twilio")
	if cfg.Port == 0 {
		cfg.Port = 4112
	}

	twin := twincore.New(cfg)
	memStore := store.New()
	memStore.Rand = twin.Rand
	// TWILIO_ACCOUNT_SID sets the account SID reported on created resources.
	if sid := os.Getenv("TWILIO_ACCOUNT_SID"); sid != "" {
		if !store.ValidAccountSID(sid) {
			log.Fatalf("TWILIO_ACCOUNT_SID must be AC plus 32 lowercase hex characters, got %q", sid)
		}
		memStore.AccountSID = sid
	}

	// API handlers
	apiHandler := api.NewHandler(memStore, twin.Middleware())
	apiHandler.Routes(twin.Router)

	// Admin control plane
	adminHandler := admin.NewHandler(memStore, twin.Middleware(), memStore.Clock)
	adminHandler.SetConfigProvider(twin)
	adminHandler.Routes(twin.Router)

	// Load seed data if provided
	if cfg.SeedFile != "" {
		data, err := os.ReadFile(cfg.SeedFile)
		if err != nil {
			log.Fatalf("failed to read seed file: %v", err)
		}
		if err := memStore.LoadState(data); err != nil {
			log.Fatalf("failed to load seed data: %v", err)
		}
		twin.Logger.Info("loaded seed data", "file", cfg.SeedFile)
	}

	twin.Logger.Info("twin-twilio ready",
		"port", cfg.Port,
	)

	if err := twin.Serve(); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
