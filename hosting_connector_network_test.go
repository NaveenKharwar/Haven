package main

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestExtraConnectorNetworkConfiguration(t *testing.T) {
	for _, tc := range []struct {
		network, ip string
		valid       bool
	}{
		{"", "", true},
		{"ingress", "172.27.0.10", true},
		{"ingress", "", false},
		{"", "172.27.0.10", false},
		{"bridge", "172.27.0.10", false},
		{"-unsafe", "172.27.0.10", false},
		{"ingress", "127.0.0.1", false},
		{"ingress", "::1", false},
	} {
		t.Run(tc.network+"/"+tc.ip, func(t *testing.T) {
			t.Setenv(connectorNetworkEnv, tc.network)
			t.Setenv(connectorIPEnv, tc.ip)
			_, _, err := extraConnectorNetwork()
			if (err == nil) != tc.valid {
				t.Fatalf("configuration error = %v, want valid %v", err, tc.valid)
			}
		})
	}
}

func TestRecoverExtraConnectorNetworkRequiresOptInAndSavedTunnel(t *testing.T) {
	store, err := LoadStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h := newHosting(store, nil, nil)
	t.Setenv(connectorNetworkEnv, "")
	t.Setenv(connectorIPEnv, "")
	if err := h.recoverExtraConnectorNetwork(context.Background()); err != nil {
		t.Fatalf("unconfigured recovery = %v", err)
	}
	t.Setenv(connectorNetworkEnv, "private-ingress")
	t.Setenv(connectorIPEnv, "172.27.0.10")
	if err := h.recoverExtraConnectorNetwork(context.Background()); err == nil || !strings.Contains(err.Error(), "saved Haven tunnel") {
		t.Fatalf("missing tunnel = %v", err)
	}
	if err := h.save(hostingState{TunnelID: "saved-tunnel"}); err != nil {
		t.Fatal(err)
	}
	if err := h.recoverExtraConnectorNetwork(context.Background()); err == nil || !strings.Contains(err.Error(), "saved connector credential") {
		t.Fatalf("missing credential = %v", err)
	}
}

func TestReconcileConnectorNetwork(t *testing.T) {
	const network, ip, tunnel = "private-ingress", "172.27.0.10", "tunnel-id"
	ctx := context.Background()
	var commands [][]string
	attachedIP := ""
	owner := tunnel
	networkDriver := "bridge"
	connectFails := false
	inspect := func(context.Context, string) (hostingDockerContainer, error) {
		var c hostingDockerContainer
		c.Config.Labels = map[string]string{"io.haven.hosting.tunnel": owner}
		c.NetworkSettings.Networks = map[string]hostingDockerNetwork{}
		if attachedIP != "" {
			c.NetworkSettings.Networks[network] = hostingDockerNetwork{IPAddress: attachedIP}
		}
		return c, nil
	}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		commands = append(commands, append([]string(nil), args...))
		if args[0] == "network" && args[1] == "inspect" {
			return []byte(`{"Name":"` + network + `","Driver":"` + networkDriver + `"}`), nil
		}
		if connectFails {
			return nil, errors.New("Docker failed")
		}
		attachedIP = ip
		return nil, nil
	}
	if err := reconcileConnectorNetwork(ctx, tunnel, network, ip, inspect, run); err != nil {
		t.Fatal(err)
	}
	wantConnect := []string{"network", "connect", "--ip", ip, network, hostingConnectorName}
	if !reflect.DeepEqual(commands[1], wantConnect) {
		t.Fatalf("connect command = %v, want %v", commands[1], wantConnect)
	}
	commands = nil
	if err := reconcileConnectorNetwork(ctx, tunnel, network, ip, inspect, run); err != nil || len(commands) != 1 {
		t.Fatalf("repeated reconciliation changed an attached connector: %v, %v", commands, err)
	}
	attachedIP = "" // A recreated container has only its initial bridge attachment.
	commands = nil
	if err := reconcileConnectorNetwork(ctx, tunnel, network, ip, inspect, run); err != nil || len(commands) != 2 {
		t.Fatalf("recreated connector was not attached: %v, %v", commands, err)
	}
	attachedIP = "172.27.0.11"
	commands = nil
	if err := reconcileConnectorNetwork(ctx, tunnel, network, ip, inspect, run); err == nil || len(commands) != 1 {
		t.Fatalf("wrong address was accepted or changed: %v, %v", commands, err)
	}
	owner = "another-tunnel"
	commands = nil
	if err := reconcileConnectorNetwork(ctx, tunnel, network, ip, inspect, run); err == nil || len(commands) != 0 {
		t.Fatalf("unowned connector was changed: %v, %v", commands, err)
	}
	owner, attachedIP = tunnel, ""
	networkDriver = "overlay"
	commands = nil
	if err := reconcileConnectorNetwork(ctx, tunnel, network, ip, inspect, run); err == nil || len(commands) != 1 {
		t.Fatalf("non-bridge network was accepted: %v, %v", commands, err)
	}
	networkDriver, connectFails = "bridge", true
	if err := reconcileConnectorNetwork(ctx, tunnel, network, ip, inspect, run); err == nil || !strings.Contains(err.Error(), "attach") {
		t.Fatalf("connection failure = %v", err)
	}
}
