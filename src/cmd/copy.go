package cmd

import (
	"fmt"
	"log"
	"os"
	"time"

	"github.com/rwilgaard/alfred-1password-search/src/internal/onepassword"
	"github.com/rwilgaard/go-alfredutils/v2/alfred/clipboard"
	"github.com/rwilgaard/go-alfredutils/v2/alfred/totp"
	alfredui "github.com/rwilgaard/go-alfredutils/v2/alfred/ui"
	"github.com/spf13/cobra"
)

// copyFields maps the list's copy actions (the modifier_* choices) to fields.
var copyFields = map[string]string{
	"Copy Password": onepassword.KeyPassword,
	"Copy Username": onepassword.KeyUsername,
	"Copy OTP":      onepassword.KeyOTP,
}

var copyCmd = &cobra.Command{
	Use:   "copy <item_id> <action>",
	Short: "copy a field of an item to the clipboard",
	Args:  cobra.ExactArgs(2),
	RunE: func(_ *cobra.Command, args []string) error {
		key, err := copyKey(args[1])
		if err != nil {
			return reportError(err)
		}
		item, err := onepassword.NewService().GetItem(args[0])
		if err != nil {
			return reportError(err)
		}
		msg, err := copyItemField(item, key)
		if err != nil {
			return reportError(err)
		}
		fmt.Println(msg) // shown by the notification after the Run Script
		return nil
	},
}

const (
	// copyItemTrigger reopens the "Copying…" window after the unlock prompt
	// closed it. Its argument is the item name; the rest is copyRequestKey.
	copyItemTrigger = "copy_item"
	copyRequestKey  = "copy_request.json"
	// copiedTrigger shows a copy message as a notification, for when the
	// window is gone.
	copiedTrigger = "copied"
	// Component id in workflow/copying.alfredui/ui.json.
	uiCopying = "copying"
)

// copyRequest carries a copy into the reopened window, since an External
// Trigger passes no variables.
type copyRequest struct {
	ItemID string `json:"item_id"`
	Action string `json:"action"`
}

// uiCopyItemCmd backs the "Copying…" window (copy_window), which stays open
// until the value is on the clipboard.
var uiCopyItemCmd = &cobra.Command{
	Use:    "ui-copy-item",
	Short:  "copy a field of an item from the copying window",
	Hidden: true,
	Run: func(_ *cobra.Command, _ []string) {
		emit(uiCopyItem())
	},
}

func uiCopyItem() alfredui.Actions {
	req := copyRequest{ItemID: cfg.ItemID, Action: os.Getenv("action")}
	reopened := os.Getenv(envReopened) != ""
	if reopened {
		if err := wf.Cache.LoadJSON(copyRequestKey, &req); err != nil {
			return copyFailed(err)
		}
		if err := wf.Cache.Delete(copyRequestKey); err != nil {
			log.Printf("[ui] copy request: %v", err)
		}
	}
	key, err := copyKey(req.Action)
	if err != nil {
		return copyFailed(err)
	}

	start := time.Now()
	item, err := onepassword.NewService().GetItem(req.ItemID)
	// A slow fetch waited on 1Password's unlock prompt, which took focus and
	// closed this window. Reopen it to copy again, now unlocked. The reopened
	// window never does this, so it can't loop.
	windowGone := time.Since(start) > unlockPromptThreshold
	if windowGone && !reopened && err == nil {
		if err := reopenCopying(req, item.Title); err == nil {
			return alfredui.Actions{}
		}
		log.Printf("[ui] reopen copying: %v", err)
	}

	var msg string
	if err == nil {
		msg, err = copyItemField(item, key)
	}
	if windowGone {
		if err != nil {
			wf.ReportError(err)
		} else if err := wf.RunTrigger(copiedTrigger, msg); err != nil {
			log.Printf("[ui] copy notification: %v", err)
		}
		// Closes the window if it's still open; no args means no notification.
		return alfredui.Actions{Finish: &alfredui.Finish{}}
	}
	if err != nil {
		return copyFailed(err)
	}
	return alfredui.Actions{Finish: &alfredui.Finish{Args: msg}}
}

func reopenCopying(req copyRequest, title string) error {
	if err := wf.Cache.StoreJSON(copyRequestKey, req); err != nil {
		return err
	}
	return wf.RunTrigger(copyItemTrigger, title)
}

func copyFailed(err error) alfredui.Actions {
	log.Printf("[ui] copy: %v", err)
	a := alfredui.NewUpdate().Status(uiCopying, err.Error()+"\nPress Esc to go back.", alfredui.ColourError)
	a.Update.Relayout = true
	return a
}

// copyKey returns the field behind a list copy action.
func copyKey(action string) (string, error) {
	key, ok := copyFields[action]
	if !ok {
		return "", fmt.Errorf("unknown copy action %q", action)
	}
	return key, nil
}

// copyItemField copies the key field of item and returns a message for the user.
func copyItemField(item *onepassword.ItemDetail, key string) (string, error) {
	recordUse(item.ID)

	f, ok := item.Lookup(key)
	if !ok {
		return "", fmt.Errorf("%s has no %s", item.Title, key)
	}
	value := f.Value
	if key == onepassword.KeyOTP {
		var err error
		if value, err = totp.Current(f.Value); err != nil {
			return "", err
		}
	}
	return copySecret(value, f.Label)
}

// copySecret copies value out of clipboard history's reach, clears it after
// clipboard_timeout seconds, and returns a message for the user.
func copySecret(value, label string) (string, error) {
	timeout := time.Duration(cfg.ClipboardTimeout) * time.Second
	if err := clipboard.CopySecret(wf, value, timeout); err != nil {
		return "", err
	}
	msg := "Copied " + label
	if timeout > 0 {
		msg += fmt.Sprintf(" — clears in %ds", cfg.ClipboardTimeout)
	}
	return msg, nil
}

// reportError shows err through the workflow's "error" trigger and returns
// nil. Run Script and background commands can't use wf.FatalError: nothing
// reads their output.
func reportError(err error) error {
	wf.ReportError(err)
	return nil
}

func init() {
	rootCmd.AddCommand(copyCmd, uiCopyItemCmd)
}
