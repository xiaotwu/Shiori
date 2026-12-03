package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/xiaotwu/shiori/server/internal/backup"
	"github.com/xiaotwu/shiori/server/internal/db"
	"github.com/xiaotwu/shiori/server/internal/model"
)

const maintenanceUsage = `usage:
  shiori admin grant <email>         make an existing account an instance administrator
  shiori backup                      take a backup now into SHIORI_BACKUP_DIR
  shiori restore --replace <file>    replace this instance's data with a backup (stop Shiori first)`

func validateMaintenanceArguments(mode string, args []string) error {
	valid := false
	switch mode {
	case "admin":
		valid = len(args) == 2 && args[0] == "grant" && args[1] != ""
	case "backup":
		valid = len(args) == 0
	case "restore":
		valid = len(args) == 2 && args[0] == "--replace" && args[1] != ""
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
	result, err := backup.Restore(ctx, cfg, args[1], db.RequiredSchema())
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
