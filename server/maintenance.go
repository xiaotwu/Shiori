package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/xiaotwu/shiori/server/internal/backup"
	"github.com/xiaotwu/shiori/server/internal/db"
	"github.com/xiaotwu/shiori/server/internal/model"
)

const maintenanceUsage = `usage:
  shiori admin grant <email>         make an existing account an instance administrator
  shiori backup                      take a backup now into SHIORI_BACKUP_DIR
  shiori restore --replace <file> [--identity <key>]
                                     replace this instance's data with a backup (stop Shiori first);
                                     an offsite copy (.age) needs the age private key
                                     (--identity - reads it from standard input)
  shiori offsite check               write, read and remove a test object in the offsite bucket
  shiori offsite list                list the encrypted copies in the offsite bucket
  shiori offsite fetch <name> <file> download one copy, still encrypted, to a new file`

func validateMaintenanceArguments(mode string, args []string) error {
	valid := false
	switch mode {
	case "admin":
		valid = len(args) == 2 && args[0] == "grant" && args[1] != ""
	case "backup":
		valid = len(args) == 0
	case "restore":
		valid = (len(args) == 2 || (len(args) == 4 && args[2] == "--identity" && args[3] != "")) &&
			args[0] == "--replace" && args[1] != ""
	case "offsite":
		valid = (len(args) == 1 && (args[0] == "check" || args[0] == "list")) ||
			(len(args) == 3 && args[0] == "fetch" && args[1] != "" && args[2] != "")
	}
	if !valid {
		return errors.New(maintenanceUsage)
	}
	return nil
}

func runAdminCommand(ctx context.Context, args []string, out io.Writer) error {
	if err := model.GrantInstanceAdminByEmail(ctx, args[1]); errors.Is(err, model.ErrUserNotFound) {
		return fmt.Errorf("no account uses %s", args[1])
	} else if err != nil {
		return err
	}
	fmt.Fprintf(out, "%s is now an instance administrator.\n", args[1])
	return nil
}

func runBackupCommand(ctx context.Context, cfg backup.Config, out io.Writer) error {
	if !cfg.Enabled() {
		return errors.New("set SHIORI_BACKUP_DIR to take backups")
	}
	record, err := backup.RunNow(ctx, cfg, db.RequiredSchema())
	if err != nil {
		return err
	}
	if record.Status != "succeeded" {
		return fmt.Errorf("backup failed: %s", record.Error)
	}
	fmt.Fprintf(out, "Backup written: %s/%s (%d bytes)\n", cfg.Dir, *record.FileName, *record.SizeBytes)
	return nil
}

func runRestore(ctx context.Context, cfg backup.Config, args []string, out io.Writer) error {
	archive := args[1]
	encrypted := strings.HasSuffix(archive, ".age")
	if encrypted != (len(args) == 4) {
		if encrypted {
			return errors.New("an offsite copy is encrypted: add --identity with the age private key file")
		}
		return errors.New("--identity is only for offsite copies, whose names end in .age")
	}
	if encrypted {
		scratch := cfg.Dir
		if scratch == "" {
			scratch = os.TempDir()
		}
		plain, err := backup.DecryptArchive(archive, args[3], scratch)
		if err != nil {
			return err
		}
		defer os.Remove(plain)
		fmt.Fprintln(out, "Decrypted the offsite copy.")
		archive = plain
	}
	result, err := backup.Restore(ctx, cfg, archive, db.RequiredSchema())
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "Restored the backup taken %s (schema %d).\n",
		result.Manifest.CreatedAt.Format("2006-01-02 15:04 MST"), result.Manifest.SchemaVersion)
	if result.PreviousFiles != "" {
		fmt.Fprintf(out, "The files that were in place are now in %s. Delete them once Shiori looks right.\n", result.PreviousFiles)
	}
	fmt.Fprintln(out, "Start Shiori again; it brings the database schema up to date on startup.")
	return nil
}

func runOffsiteCommand(ctx context.Context, cfg backup.Config, args []string, out io.Writer) error {
	offsite := cfg.Offsite
	if offsite == nil {
		return errors.New("offsite copies are off: set SHIORI_OFFSITE_ENDPOINT and the other SHIORI_OFFSITE_* settings")
	}
	switch args[0] {
	case "check":
		if err := backup.CheckOffsite(ctx, offsite); err != nil {
			return err
		}
		fmt.Fprintf(out, "Offsite storage works: Shiori can write, read, list and delete in %s/%s.\n", offsite.Bucket, offsite.Prefix)
	case "list":
		copies, total, err := backup.ListOffsite(ctx, offsite)
		if err != nil {
			return err
		}
		table := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
		fmt.Fprintln(table, "NAME\tSIZE\tSTORED (UTC)")
		for _, copy := range copies {
			fmt.Fprintf(table, "%s\t%d\t%s\n", copy.Name(offsite.Prefix), copy.Size, copy.Modified.UTC().Format("2006-01-02 15:04"))
		}
		table.Flush()
		fmt.Fprintf(out, "%d copies; %d bytes in %s/%s with every version counted (limit %d).\n",
			len(copies), total, offsite.Bucket, offsite.Prefix, offsite.Limit)
	case "fetch":
		written, err := backup.FetchOffsite(ctx, offsite, args[1], args[2])
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Downloaded %s (%d bytes, still encrypted). Restore it with: shiori restore --replace %s --identity <key>\n",
			args[2], written, args[2])
	}
	return nil
}
