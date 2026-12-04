package main

// The run tab's 最近使ったグループ (🔍 探す) lives in the app's memory, not
// in the page's Web storage: a group name is a customer or site name, and
// WebView2 writes Web storage to disk unencrypted. Kept here it outlives the
// page reloads of a lock and a language switch; it ends with the app and
// with the vault (CreateVault / ResetVault). (review 2026-12-04 B)

const runRecentMax = 5

// GetRunRecent returns the groups last chosen on the run tab, newest first;
// nothing while the vault is locked.
func (a *App) GetRunRecent() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return []string{}
	}
	return append([]string{}, a.runRecent...)
}

// SetRunRecent keeps the page's list (at most runRecentMax, no blanks or
// repeats); ignored while locked.
func (a *App) SetRunRecent(names []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return
	}
	a.runRecent = cleanRunRecent(names)
}

func cleanRunRecent(names []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, n := range names {
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
		if len(out) == runRecentMax {
			break
		}
	}
	return out
}
