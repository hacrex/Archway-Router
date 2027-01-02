package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"

	"github.com/example/archway/internal/budget"
	"github.com/example/archway/internal/store"
)

// The gateway must be stopped to inspect/reconcile its persistent journal.
// No provider calls are made and legacy history is not modified.
func budgetLedger(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: archway ledger pending|reconcile")
	}
	action := args[0]
	fs := flag.NewFlagSet("ledger "+action, flag.ContinueOnError)
	id := fs.String("id", "", "reservation id")
	actual := fs.Float64("actual-usd", math.NaN(), "verified actual provider charge in USD")
	base, err := loadCfg(fs, args[1:])
	if err != nil {
		return err
	}
	if action != "pending" && action != "reconcile" {
		return errors.New("usage: archway ledger pending|reconcile")
	}
	if action == "reconcile" && (*id == "" || math.IsNaN(*actual) || *actual < 0) {
		return errors.New("reconcile requires -id and explicit nonnegative -actual-usd from provider billing")
	}
	mgr, err := loadAll(base)
	if err != nil {
		return err
	}
	cfg := mgr.Effective()
	if !cfg.StrictBudget {
		return errors.New("strict_budget must be enabled")
	}
	lock, err := budget.LockDirectory(cfg.DataDir)
	if err != nil {
		return err
	}
	defer lock.Close()
	st, err := store.OpenJSONL(cfg.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()
	records, err := st.StrictRecent()
	if err != nil {
		return err
	}
	l, err := budget.OpenLedger(cfg.DataDir, records)
	if err != nil {
		return err
	}
	defer l.Close()
	if action == "pending" {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(l.Pending())
	}
	if err := l.Reconcile(*id, *actual); err != nil {
		return err
	}
	fmt.Println("Reservation reconciled against operator-supplied provider billing.")
	return nil
}
