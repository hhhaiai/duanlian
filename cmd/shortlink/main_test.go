package main

import "testing"

func TestParseCommandDefaultsToServe(t *testing.T) {
	command, err := parseCommand(nil)
	if err != nil {
		t.Fatalf("parseCommand() error = %v", err)
	}
	if command.name != "serve" {
		t.Fatalf("command = %+v", command)
	}
}

func TestParseCommandAcceptsExplicitServe(t *testing.T) {
	command, err := parseCommand([]string{"serve"})
	if err != nil || command.name != "serve" {
		t.Fatalf("parseCommand() = %+v, %v", command, err)
	}
}

func TestParseCommandAcceptsBackupFlags(t *testing.T) {
	command, err := parseCommand([]string{"backup", "--database", "/data/source.db", "--output", "/backup/out.db"})
	if err != nil {
		t.Fatalf("parseCommand() error = %v", err)
	}
	if command.name != "backup" || command.database != "/data/source.db" || command.output != "/backup/out.db" {
		t.Fatalf("command = %+v", command)
	}
}

func TestParseCommandUsesDatabaseEnvironmentDefault(t *testing.T) {
	t.Setenv("DATABASE_PATH", "/env/links.db")
	command, err := parseCommand([]string{"backup", "--output", "/backup/out.db"})
	if err != nil || command.database != "/env/links.db" {
		t.Fatalf("parseCommand() = %+v, %v", command, err)
	}
}

func TestParseCommandRejectsInvalidCommands(t *testing.T) {
	tests := [][]string{
		{"unknown"},
		{"serve", "extra"},
		{"backup"},
		{"backup", "--output", "/backup/out.db", "extra"},
	}
	for _, args := range tests {
		if _, err := parseCommand(args); err == nil {
			t.Fatalf("parseCommand(%q) error = nil", args)
		}
	}
}
