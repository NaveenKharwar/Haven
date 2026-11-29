package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type coolifyUpdateStatus struct {
	Installed       bool      `json:"installed"`
	Current         string    `json:"current,omitempty"`
	Approved        string    `json:"approved,omitempty"`
	Latest          string    `json:"latest,omitempty"`
	UpdateAvailable bool      `json:"updateAvailable"`
	ApprovalNeeded  bool      `json:"approvalNeeded"`
	Unsupported     bool      `json:"unsupported,omitempty"`
	Checked         time.Time `json:"checked"`
	Error           string    `json:"error,omitempty"`
}

type coolifyVersionsPayload struct {
	Stable struct {
		Coolify struct {
			Version string `json:"version"`
		} `json:"coolify"`
	} `json:"stable"`
}

func (h *Hosting) detectCoolifyVersion(ctx context.Context, st hostingState, keys hostingSecrets) (string, error) {
	if st.Coolify.URL != "" && keys.Coolify != "" {
		c := h.coolify(st, keys)
		if v, err := c.version(ctx); err == nil && v != "" {
			return strings.TrimPrefix(strings.TrimSpace(v), "v"), nil
		}
	}
	if h.docker != nil {
		if c, err := h.inspectContainer(ctx, "coolify"); err == nil && c.Config.Image != "" {
			parts := strings.Split(c.Config.Image, ":")
			if len(parts) > 1 {
				tag := strings.TrimPrefix(strings.TrimSpace(parts[len(parts)-1]), "v")
				if _, err := parseCoolifySemver(tag); err == nil {
					return tag, nil
				}
			}
		}
	}
	return "", errors.New("Could not determine installed Coolify version.")
}

func (h *Hosting) fetchLatestCoolifyVersion(ctx context.Context) (string, error) {
	url := h.coolifyVersionsURL
	if url == "" {
		url = "https://cdn.coollabs.io/coolify/versions.json"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("upstream versions endpoint returned HTTP %d", resp.StatusCode)
	}
	var payload coolifyVersionsPayload
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	ver := strings.TrimPrefix(strings.TrimSpace(payload.Stable.Coolify.Version), "v")
	if ver == "" {
		return "", errors.New("upstream versions payload did not contain a stable Coolify version")
	}
	return ver, nil
}

func (h *Hosting) checkCoolifyUpdate(ctx context.Context, force bool) (coolifyUpdateStatus, error) {
	h.coolifyUpdateMu.Lock()
	defer h.coolifyUpdateMu.Unlock()

	if !force && !h.coolifyUpdateCheck.Checked.IsZero() && time.Since(h.coolifyUpdateCheck.Checked) < 6*time.Hour && h.coolifyUpdateCheck.Installed {
		return h.coolifyUpdateCheck, nil
	}

	st, keys, err := h.load()
	if err != nil {
		return coolifyUpdateStatus{Installed: true, Checked: time.Now(), Error: err.Error()}, err
	}

	installation := h.coolifyInstallation(ctx)
	connected := st.Coolify.URL != "" && keys.Coolify != ""
	if installation.Status == "not-installed" && !connected {
		status := coolifyUpdateStatus{Installed: false, Checked: time.Now()}
		h.coolifyUpdateCheck = status
		return status, nil
	}

	status := coolifyUpdateStatus{
		Installed: true,
		Approved:  st.coolifyVersion(),
		Checked:   time.Now(),
	}

	current, err := h.detectCoolifyVersion(ctx, st, keys)
	if err == nil {
		status.Current = current
	}

	latest, err := h.fetchLatestCoolifyVersion(ctx)
	if err == nil {
		status.Latest = latest
	} else if status.Error == "" {
		status.Error = err.Error()
	}

	if status.Latest != "" {
		latSem, latErr := parseCoolifySemver(status.Latest)
		if latErr == nil && latSem.major != 4 {
			status.Unsupported = true
		} else if latErr == nil && status.Current != "" {
			curSem, curErr := parseCoolifySemver(status.Current)
			if curErr == nil && latSem.compare(curSem) > 0 {
				status.UpdateAvailable = true
			}
		}
	}

	if status.Current != "" {
		curSem, curErr := parseCoolifySemver(status.Current)
		appSem, appErr := parseCoolifySemver(status.Approved)
		if curErr == nil && appErr == nil && curSem.compare(appSem) > 0 {
			status.ApprovalNeeded = true
		}
	}

	h.coolifyUpdateCheck = status
	return status, nil
}

func (h *Hosting) applyCoolifyUpdate(ctx context.Context, j *Job, st hostingState, keys hostingSecrets, target string) error {
	target = strings.TrimPrefix(strings.TrimSpace(target), "v")
	if target == "" {
		return errors.New("Target Coolify version is required.")
	}
	targetSem, err := parseCoolifySemver(target)
	if err != nil || targetSem.major != 4 || !coolifyVersionAllowed(target) {
		return fmt.Errorf("Target version %q is not a supported Coolify 4.x release.", target)
	}

	current, _ := h.detectCoolifyVersion(ctx, st, keys)

	// Approve-only path: Coolify is already running at the target version.
	if current != "" && current == target {
		j.Logf("Verifying running Coolify %s installation.", target)
		if st.Coolify.URL != "" && keys.Coolify != "" {
			c := h.coolify(st, keys)
			if v, err := c.version(ctx); err != nil || v != target {
				return fmt.Errorf("Coolify did not report version %s: %v", target, err)
			}
		}
		st.ApprovedCoolifyVersion = target
		if err := h.save(st); err != nil {
			return err
		}
		h.catalogMu.Lock()
		h.catalog = nil
		h.catalogMu.Unlock()
		h.coolifyUpdateMu.Lock()
		h.coolifyUpdateCheck = coolifyUpdateStatus{}
		h.coolifyUpdateMu.Unlock()
		j.Logf("Coolify %s is approved for Haven.", target)
		return nil
	}

	// Upgrade path: run the pinned installer for target version.
	j.Logf("Downloading installer for Coolify %s.", target)
	path, err := h.downloadCoolifyInstaller(ctx)
	if err != nil {
		return err
	}
	j.Logf("Running the Coolify %s updater with AUTOUPDATE=false.", target)
	if err := hostStream(ctx, j, []string{"AUTOUPDATE=false"}, "bash", path, target); err != nil {
		return fmt.Errorf("The Coolify installer failed: %w", err)
	}

	j.Logf("Waiting for Coolify to become ready at version %s.", target)
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	waitCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	ready := false
	for !ready {
		select {
		case <-waitCtx.Done():
			return fmt.Errorf("Coolify did not report version %s within the expected time.", target)
		case <-ticker.C:
			cur, err := h.detectCoolifyVersion(ctx, st, keys)
			if err == nil && cur == target {
				ready = true
			}
		}
	}

	st.ApprovedCoolifyVersion = target
	if err := h.save(st); err != nil {
		return err
	}
	h.catalogMu.Lock()
	h.catalog = nil
	h.catalogMu.Unlock()
	h.coolifyUpdateMu.Lock()
	h.coolifyUpdateCheck = coolifyUpdateStatus{}
	h.coolifyUpdateMu.Unlock()

	j.Logf("Coolify was successfully updated to %s and approved for Haven.", target)
	return nil
}
