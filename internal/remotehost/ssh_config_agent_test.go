package remotehost

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func TestSSHConfigImportedHostAuthenticatesWithLocalAgent(t *testing.T) {
	agentPath, listener := listenSSHConfigTestAgent(t)
	keyring := agent.NewKeyring()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := keyring.Add(agent.AddedKey{PrivateKey: private}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { defer c.Close(); _ = agent.ServeAgent(keyring, c) }(conn)
		}
	}()
	t.Setenv("SSH_AUTH_SOCK", agentPath)
	serverKey, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	serverConfig := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if !bytes.Equal(key.Marshal(), serverKey.PublicKey().Marshal()) {
			return nil, failure("test_key", "unexpected key")
		}
		return nil, nil
	}}
	serverConfig.AddHostKey(serverKey)
	sshListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sshListener.Close() })
	options := []string{"", ` IdentityAgent "` + agentPath + "\"\n", " IdentityAgent SSH_AUTH_SOCK\n"}
	if runtime.GOOS != "windows" {
		t.Setenv("HOME", filepath.Dir(agentPath))
		options = append(options, " IdentityAgent \"~/"+filepath.Base(agentPath)+"\"\n")
	}
	serverErrors := make(chan error, len(options))
	go func() {
		for range options {
			conn, err := sshListener.Accept()
			if err != nil {
				serverErrors <- err
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			client, _, _, err := ssh.NewServerConn(conn, serverConfig)
			if err == nil {
				_ = client.Close()
			} else {
				_ = conn.Close()
			}
			serverErrors <- err
		}
	}()
	for _, option := range options {
		preview, err := parseSSHConfig(strings.NewReader("Host fixture\n IdentityFile C:/NEVER_OPEN\n UseKeychain yes\n AddKeysToAgent yes\n"+option), "user")
		if err != nil || len(preview.Hosts) != 1 {
			t.Fatalf("preview: %+v %v", preview, err)
		}
		if strings.Contains(option, "~/") {
			// A missing path would silently fall back to SSH_AUTH_SOCK.
			t.Setenv("SSH_AUTH_SOCK", "")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		method, cleanup, err := authentication(ctx, preview.Hosts[0], ConnectSecrets{})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if method == nil {
			t.Fatal("no agent authentication method")
		}
		conn, err := net.DialTimeout("tcp", sshListener.Addr().String(), 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		client, _, _, err := ssh.NewClientConn(conn, sshListener.Addr().String(), &ssh.ClientConfig{User: "user", Auth: []ssh.AuthMethod{method}, HostKeyCallback: ssh.FixedHostKey(serverKey.PublicKey())})
		if err != nil {
			_ = conn.Close()
			cleanup()
			cancel()
			t.Fatal(err)
		}
		_ = client.Close()
		cleanup()
		cancel()
		if err := <-serverErrors; err != nil {
			t.Fatal(err)
		}
	}
	// An unavailable agent must report failure, never fall back to IdentityFile.
	t.Setenv("SSH_AUTH_SOCK", agentPath+"-missing")
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, _, err = authentication(ctx, HostProfile{Auth: AuthConfig{Kind: "agent"}}, ConnectSecrets{})
	if typed, ok := err.(*Error); !ok || typed.Code != "agent_unavailable" {
		t.Fatalf("unavailable agent: %v", err)
	}
}

func TestAgentApprovalAfterListingTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		keyring := agent.NewKeyring()
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if err := keyring.Add(agent.AddedKey{PrivateKey: private}); err != nil {
			t.Fatal(err)
		}
		go func() {
			defer server.Close()
			_ = agent.ServeAgent(keyring, server)
		}()
		keys, err := agentSigners(client)
		if err != nil || len(keys) != 1 {
			t.Fatalf("listed %d keys: %v", len(keys), err)
		}
		// Dial and approve after the listing deadline, within the SSH handshake budget.
		time.Sleep(16 * time.Second)
		if _, err := keys[0].Sign(rand.Reader, []byte("handshake")); err != nil {
			t.Fatalf("sign after listing: %v", err)
		}
	})
}

func TestUnresponsiveAgentStillTimesOutDuringListing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, server := net.Pipe()
		defer client.Close()
		defer server.Close()
		if _, err := agentSigners(client); err == nil {
			t.Fatal("silent agent returned keys")
		}
	})
}
