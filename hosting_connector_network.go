package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
)

const connectorNetworkEnv = "HAVEN_HOSTING_CONNECTOR_NETWORK"
const connectorIPEnv = "HAVEN_HOSTING_CONNECTOR_IP"

var connectorNetworkName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// An optional, operator-managed network for a Coolify application outside Haven's guided sites.
// Both settings are required; no network is created or removed by Haven.
func extraConnectorNetwork() (network, ip string, err error) {
	network, ip = os.Getenv(connectorNetworkEnv), os.Getenv(connectorIPEnv)
	if network == "" && ip == "" {
		return "", "", nil
	}
	addr, parseErr := netip.ParseAddr(ip)
	if !connectorNetworkName.MatchString(network) || network == "bridge" || network == "host" || network == "none" ||
		parseErr != nil || !addr.Is4() || !addr.IsPrivate() {
		return "", "", errors.New("Configure a user-defined connector network and a fixed IPv4 address.")
	}
	return network, addr.String(), nil
}

type connectorInspect func(context.Context, string) (hostingDockerContainer, error)
type connectorCommand func(context.Context, ...string) ([]byte, error)

func reconcileConnectorNetwork(ctx context.Context, id, network, ip string, inspect connectorInspect, run connectorCommand) error {
	connector, err := inspect(ctx, hostingConnectorName)
	if err != nil || connector.Config.Labels["io.haven.hosting.tunnel"] != id {
		return errors.New("The configured connector network needs the expected Haven-owned tunnel container.")
	}
	out, err := run(ctx, "network", "inspect", "--format", "{{json .}}", network)
	var info struct {
		Name   string `json:"Name"`
		Driver string `json:"Driver"`
	}
	if err != nil || json.Unmarshal(out, &info) != nil || info.Name != network || info.Driver != "bridge" {
		return errors.New("The configured connector network must be an existing user-defined bridge network.")
	}
	if attached, ok := connector.NetworkSettings.Networks[network]; ok {
		if attached.IPAddress != ip {
			return errors.New("The connector has a different address on the configured network; review its attachment.")
		}
		return nil
	}
	if _, err := run(ctx, "network", "connect", "--ip", ip, network, hostingConnectorName); err != nil {
		return errors.New("Couldn't attach the connector to its configured network and address.")
	}
	return nil
}

func (h *Hosting) reconcileExtraConnectorNetwork(ctx context.Context, id string) error {
	network, ip, err := extraConnectorNetwork()
	if err != nil || network == "" {
		return err
	}
	return reconcileConnectorNetwork(ctx, id, network, ip, h.inspectContainer, h.docker.run)
}

// Recovery uses the locally saved connector token; it does not call Cloudflare or alter routes.
func (h *Hosting) recoverExtraConnectorNetwork(ctx context.Context) error {
	network, _, err := extraConnectorNetwork()
	if err != nil || network == "" {
		return err
	}
	st, _, err := h.load()
	if err != nil || st.TunnelID == "" {
		return errors.New("The configured connector network needs a saved Haven tunnel.")
	}
	token, err := os.ReadFile(filepath.Join(h.dir, "connector", "token"))
	if err != nil || len(token) == 0 {
		return errors.New("The configured connector network needs a saved connector credential.")
	}
	return h.ensureConnector(ctx, st.TunnelID, string(token))
}
