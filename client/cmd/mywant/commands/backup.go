package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"time"

	"mywant/client"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// BackupCmd is the server's backup (GET /api/v1/backup): what ~/.mywant
// holds that could not be made again, as one zip.
var BackupCmd = &cobra.Command{
	Use:   "backup",
	Short: "Back up the server (a zip of what could not be made again), or put one back",
	Long: `The server's backup: what ~/.mywant holds that could not be made again — the wants'
state, each want's bond with each character (want-contexts), the stories, characters,
things, worlds, plans and acts, what Laya learnt — as one zip with a manifest.json.

Not in it: secrets (config.yaml's environments are kept by name only), logs, caches,
what is made again by itself (tiles), the customs (customs.txt lists them, to install
again) and the pictures of things (listed by hash, sent apart).

Examples:
  mywant backup create -o mywant-backup.zip
  mywant backup manifest
  mywant backup restore mywant-backup.zip --dry-run
  mywant backup restore mywant-backup.zip     # taken in when the server next starts`,
}

var backupCreateCmd = &cobra.Command{
	Use:   "create",
	Short: "Write the server's backup to a zip",
	RunE: func(cmd *cobra.Command, args []string) error {
		out, _ := cmd.Flags().GetString("output")
		if out == "" {
			out = "mywant-backup-" + time.Now().Format("2006-01-02") + ".zip"
		}
		data, hash, err := client.NewClientWithTimeout(viper.GetString("server"), 5*time.Minute).GetBackup()
		if err != nil {
			return err
		}
		if err := os.WriteFile(out, data, 0600); err != nil {
			return err
		}
		fmt.Printf("%s (%d bytes, content %s)\n", out, len(data), short(hash))
		return nil
	},
}

var backupManifestCmd = &cobra.Command{
	Use:   "manifest",
	Short: "What a backup made now would hold",
	RunE: func(cmd *cobra.Command, args []string) error {
		m, err := client.NewClient(viper.GetString("server")).GetBackupManifest()
		if err != nil {
			return err
		}
		data, _ := json.MarshalIndent(m, "", "  ")
		fmt.Println(string(data))
		return nil
	},
}

var backupRestoreCmd = &cobra.Command{
	Use:   "restore <backup.zip>",
	Short: "Put a backup back (taken in when the server next starts)",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		dry, _ := cmd.Flags().GetBool("dry-run")
		data, err := os.ReadFile(args[0])
		if err != nil {
			return err
		}
		rep, err := client.NewClientWithTimeout(viper.GetString("server"), 5*time.Minute).RestoreBackup(data, dry)
		if err != nil {
			return err
		}
		files, _ := rep["files"].([]any)
		fmt.Printf("backup of %v: %d files\n", rep["generated_at"], len(files))
		for _, s := range asStrings(rep["skipped"]) {
			fmt.Println("  not put back:", s)
		}
		for _, c := range asStrings(rep["customs"]) {
			fmt.Println("  custom to install again:", c)
		}
		if dry {
			fmt.Println("(dry run: nothing put back)")
		} else {
			fmt.Println("put back: taken in when the server next starts (mywant stop && mywant start -D); what it replaces is kept as *.before-restore")
		}
		return nil
	},
}

func asStrings(v any) []string {
	l, _ := v.([]any)
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, fmt.Sprint(x))
	}
	return out
}

func short(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

func init() {
	backupCreateCmd.Flags().StringP("output", "o", "", "the zip to write (default mywant-backup-<date>.zip)")
	backupRestoreCmd.Flags().Bool("dry-run", false, "only say what it holds")
	BackupCmd.AddCommand(backupCreateCmd, backupManifestCmd, backupRestoreCmd)
}
