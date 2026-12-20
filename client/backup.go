package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// GetBackup is the server's backup, as a zip (GET /api/v1/backup), and its
// content hash.
func (c *Client) GetBackup() ([]byte, string, error) {
	resp, err := c.doRequest("GET", "/api/v1/backup", nil, "application/json")
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("backup: HTTP %d: %s", resp.StatusCode, data)
	}
	return data, resp.Header.Get("X-Backup-Content-Hash"), nil
}

// GetBackupManifest is what a backup made now would hold.
func (c *Client) GetBackupManifest() (map[string]any, error) {
	var out map[string]any
	if err := c.Request("GET", "/api/v1/backup/manifest", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// RestoreBackup puts a backup zip back on the server (taken in when it next
// starts); dryRun only says what it holds.
func (c *Client) RestoreBackup(zip []byte, dryRun bool) (map[string]any, error) {
	path := "/api/v1/backup/restore"
	if dryRun {
		path += "?dry_run=1"
	}
	resp, err := c.doRequest("POST", path, zip, "application/zip")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("restore: HTTP %d: %s", resp.StatusCode, data)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	return out, nil
}
