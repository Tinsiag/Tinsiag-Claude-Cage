package workbench

import (
	"strings"
	"testing"
)

func TestCLIStartupDialogs(t *testing.T) {
	for _, tc := range []struct{ text, want string }{
		{"\x1b[31mWARNING: Loading development channels\x1b[0m\r\nChannels: server:cage\r\nI am using this for local development", "channel"},
		{"Quick safety check: is this a project you created or one you trust?\r\n/work/project\r\nYes, I trust this folder", "project"},
		{"Accessing workspace: /work/project Quick safety check: Is this a project you created or one you trust? ❯ 1. Yes, I trust this folder 2. No, exit", "project"},
		{"Quick safety check: is this a project you created or one you trust? /other/project Yes, I trust this folder", ""},
		{"WARNING: Loading development channels Channels: server:other I am using this for local development", ""},
		{"WARNING: Loading development channels Channels: server:cage-extra 1. I am using this for local development", ""},
		{"WARNING: Loading development channels Channels: server:cage,server:other 1. I am using this for local development", ""},
		{"WARNING: Loading development channels Channels: server:cage ❯ 1. I am using this for local development", "channel"},
		{"Do you want to proceed? 1. Yes 2. No", ""},
		{"New MCP server found in this project: other Use this MCP server", ""},
		{"Do you want to use this API key?", ""},
	} {
		if got := cliStartupDialog(cliStartupText([]byte(tc.text)), "/work/project", "cage", nil); got.name != tc.want || got.name != "" && got.keys() != "\r" {
			t.Errorf("dialog %q: %q %q, want %q", tc.text, got.name, got.keys(), tc.want)
		}
	}
	dialog := cliStartupDialog(cliStartupText([]byte("Quick safety check: is this a project you created or one you trust? /work/project ❯ No, exit Yes, I trust this folder")), "/work/project", "cage", nil)
	if dialog.name != "project" || dialog.keys() != "\x1b[B\r" {
		t.Errorf("a preselected refusal was confirmed: %q %q", dialog.name, dialog.keys())
	}
}

func TestChannelStartupOnlyAcceptsThisConnection(t *testing.T) {
	current := "1a53911b-5ee6-4f97-8e82-b905c714ab07"
	text := cliStartupText([]byte("WARNING: Loading development channels\nChannels: server:" + current + "\n❯ 1. I am using this for local development"))
	if cliStartupDialog(text, "", current, nil).name != "channel" || cliStartupDialog(text, "", "cage", nil).name != "" {
		t.Fatal("did not bind startup dialog to the actual channel")
	}
}

// What Claude Code 2.1.354 draws for each added folder: first without a
// cursor, while it still ignores keys, then with one on the refusal.
func addedFolderScreen(folder string) string {
	rule := "\x1b[38;5;130m" + strings.Repeat("─", 80) + "\x1b[m\r\r\n"
	return rule + " \x1b[38;5;130;1mAdding a new directory:\x1b[m\r\r\n\r\n \x1b[1m" + folder + "\x1b[m\r\r\n\r\n" +
		" This session hasn't worked here before. Is this a directory you created or one\r\r\n you trust?\r\r\n" +
		" Claude Code'll be able to read, edit, and execute files here.\r\r\n\r\n   \x1b[38;5;240mNo, start without it\x1b[m\r\r\n   \x1b[38;5;240mYes, add it\x1b[m\r\r\n\r\n" +
		" \x1b[38;5;240menter to confirm · \x1b[21Gesc to exit\x1b[m\r\r\n\r\x1b[4A \x1b[38;5;63m❯ \x1b[4GNo, start without it\r\r\n   \x1b[mYes, add it\x1b[2G\x1b[A"
}

func TestAddedFoldersAreConfirmedInTurn(t *testing.T) {
	added := []string{"/work/extra-1", "/work/extra-10"}
	find := func(screens ...string) cliDialog {
		return cliStartupDialog(cliStartupText([]byte(strings.Join(screens, ""))), "/work/project", "cage", added)
	}
	first := find(addedFolderScreen("/work/extra-1"))
	if first.name != "folder:/work/extra-1" || first.keys() != "\x1b[B\r" || first.left {
		t.Fatalf("%q %q", first.name, first.keys())
	}
	if second := find(addedFolderScreen("/work/extra-1"), addedFolderScreen("/work/extra-10")); second.name != "folder:/work/extra-10" || second.keys() != "\x1b[B\r" {
		t.Fatalf("%q %q", second.name, second.keys())
	}
	// The user moved the cursor in the computer's terminal.
	if moved := find(addedFolderScreen("/work/extra-1"), "\r\x1b[1A   No, start without it\r\n \x1b[38;5;63m❯ \x1b[4GYes, add it"); moved.keys() != "\r" {
		t.Fatalf("%q", moved.keys())
	}
	for _, folder := range []string{"/work", "/work/extra", "/work/extra-2", "/work/extra-1/inner", "/work/extra-100"} {
		if other := find(addedFolderScreen(folder)); other.name != "" {
			t.Errorf("%s was confirmed as %s", folder, other.name)
		}
	}
	channel := "\r\n" + strings.Repeat("─", 80) + "\r\n WARNING: Loading development channels\r\n Channels: server:cage\r\n ❯ 1. I am using this for local development\r\n   2. Exit\r\n"
	if next := find(addedFolderScreen("/work/extra-1"), addedFolderScreen("/work/extra-10"), channel); next.name != "channel" || next.keys() != "\r" || next.left {
		t.Fatalf("%q %q", next.name, next.keys())
	}
	// Looking again must not type into whatever followed an answered question.
	for name, screens := range map[string][]string{
		"another question": {addedFolderScreen("/work/extra-1"), "\r\n" + strings.Repeat("─", 80) + "\r\n Something new? ❯ No Yes"},
		"the prompt":       {channel, " ▐▛███▛█ Claude Code v2.1.354\r\n > "},
	} {
		if dialog := find(screens...); !dialog.left {
			t.Errorf("%s: %q still counts as open", name, dialog.name)
		}
	}
}

func TestStartupNoticeShowsTheOpenQuestion(t *testing.T) {
	screen := "Adding a new directory:\n/work/other\nThis session hasn't worked here before. Is this a directory you created or one\nyou trust?"
	notice := cliStartupNotice([]byte("bash: old output\r\n" + addedFolderScreen("/work/other")))
	if !strings.Contains(notice, "确认") || !strings.Contains(notice, screen) || strings.Contains(notice, "old output") || strings.ContainsAny(notice, "\x1b─") {
		t.Fatalf("%q", notice)
	}
	if notice := cliStartupNotice([]byte(addedFolderScreen("/work/other") + " ▐▛███▛█ Claude Code v2.1.354")); !strings.Contains(notice, "通道") {
		t.Fatalf("%q", notice)
	}
	if notice := cliStartupNotice(nil); notice == "" {
		t.Fatal("no reason given")
	}
}
