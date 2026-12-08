package main

// Channel table: every channel the page calls through window.yanoteAPI (src/lib/desktopBridge.ts).

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"yanote/internal/agy"
	"yanote/internal/claude"
	"yanote/internal/clipimg"
	"yanote/internal/codex"
	"yanote/internal/config"
	"yanote/internal/envpath"
	"yanote/internal/export"
	"yanote/internal/files"
	"yanote/internal/filetree"
	"yanote/internal/ipc"
	"yanote/internal/logsvc"
	"yanote/internal/mobile"
	"yanote/internal/speech"
	"yanote/internal/terminal"
	"yanote/internal/winapi"
)

func (a *App) register() {
	r := a.router

	// --- Window ---
	r.Handle("window:minimize", func(ipc.Args) (any, error) { runtime.WindowMinimise(a.ctx); return nil, nil })
	r.Handle("window:maximize", func(ipc.Args) (any, error) {
		was := runtime.WindowIsMaximised(a.ctx)
		runtime.WindowToggleMaximise(a.ctx)
		return !was, nil
	})
	r.Handle("window:close", func(ipc.Args) (any, error) { runtime.Quit(a.ctx); return nil, nil })
	r.Handle("window:isMaximized", func(ipc.Args) (any, error) { return runtime.WindowIsMaximised(a.ctx), nil })
	// Applied live while the slider moves, persisted once it settles
	r.Handle("window:setOpacity", func(args ipc.Args) (any, error) {
		opacity := config.ClampOpacity(args.Float(0))
		winapi.SetOpacity(opacity)
		a.opacityMu.Lock()
		if a.opacityTimer != nil {
			a.opacityTimer.Stop()
		}
		a.opacityTimer = time.AfterFunc(300*time.Millisecond, func() { a.updateConfig(map[string]any{"opacity": opacity}) })
		a.opacityMu.Unlock()
		return opacity, nil
	})

	// --- App ---
	r.Handle("app:takeOpenTarget", func(ipc.Args) (any, error) {
		a.openMu.Lock()
		t := a.pendingTarget
		a.pendingTarget = nil
		a.openMu.Unlock()
		if t == nil {
			return nil, nil
		}
		return a.applyOpenTarget(t), nil
	})
	r.Handle("app:getLocaleInfo", func(ipc.Args) (any, error) { return a.lang.Info(), nil })
	// Another window (another project); a folder opens there
	r.Handle("app:newWindow", func(args ipc.Args) (any, error) {
		if err := a.newWindow(args.Str(0)); err != nil {
			return false, err
		}
		return true, nil
	})
	r.Handle("app:getVersion", func(ipc.Args) (any, error) { return appVersion, nil })
	r.Handle("app:revealInExplorer", func(args ipc.Args) (any, error) {
		p := args.Str(0)
		if p != "" && files.Exists(p) {
			showInFolder(p)
			return map[string]any{"success": true}, nil
		}
		if np := a.notesPath(); np != "" && files.Exists(np) {
			if err := shellOpen(np); err != nil {
				return map[string]any{"success": false, "error": err.Error()}, nil
			}
			return map[string]any{"success": true}, nil
		}
		return map[string]any{"success": false, "error": "No se encontró la ruta"}, nil
	})
	r.Handle("app:notify", func(args ipc.Args) (any, error) {
		var p struct {
			Title         *string `json:"title"`
			Body          string  `json:"body"`
			TabID         string  `json:"tabId"`
			SkipIfFocused bool    `json:"skipIfFocused"`
		}
		if !args.Decode(0, &p) || p.Title == nil {
			return false, nil
		}
		if p.SkipIfFocused && winapi.IsLookingAt() {
			return false, nil
		}
		return winapi.Notify(*p.Title, p.Body, a.slot, p.TabID, a.iconPath), nil
	})
	// Undo/redo/cut/copy/paste run in the page itself (desktopBridge.ts); kept for completeness
	r.Handle("app:editCommand", func(ipc.Args) (any, error) { return false, nil })
	r.Handle("spelling:replace", func(ipc.Args) (any, error) { return false, nil })
	r.Handle("shell:openPath", func(args ipc.Args) (any, error) {
		p := args.Str(0)
		if p == "" {
			return "", nil
		}
		if err := shellOpen(p); err != nil {
			return err.Error(), nil
		}
		return "", nil
	})
	r.Handle("shell:openExternal", func(args ipc.Args) (any, error) {
		u := args.Str(0)
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			runtime.BrowserOpenURL(a.ctx, u)
			return true, nil
		}
		return false, nil
	})

	// --- Log ---
	r.Handle("log:write", func(args ipc.Args) (any, error) {
		var e logsvc.RendererEntry
		if !args.Decode(0, &e) {
			return false, nil
		}
		return a.logService.WriteFromRenderer(&e), nil
	})
	r.Handle("log:reveal", func(ipc.Args) (any, error) { showInFolder(a.logService.FilePath); return nil, nil })

	// --- File system ---
	r.Handle("fs:getNotesPath", func(ipc.Args) (any, error) { return a.notesPath(), nil })
	r.Handle("fs:setNotesPath", func(args ipc.Args) (any, error) {
		p := args.Str(0)
		if p != "" && files.Exists(p) {
			a.updateConfig(map[string]any{"notesPath": p})
			if err := files.EnsureNotesDir(p); err != nil {
				return nil, err
			}
			return map[string]any{"success": true, "path": p}, nil
		}
		return map[string]any{"success": false, "error": "La ruta no existe"}, nil
	})
	r.Handle("fs:selectFolder", func(ipc.Args) (any, error) {
		dir, err := a.openDirectory(a.lang.T("Seleccionar carpeta para notas"), a.notesPath())
		if err != nil || dir == "" {
			return nil, err
		}
		a.updateConfig(map[string]any{"notesPath": dir})
		if err := files.EnsureNotesDir(dir); err != nil {
			return nil, err
		}
		return dir, nil
	})
	r.Handle("fs:openMarkdownFile", func(ipc.Args) (any, error) {
		paths, err := runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{
			Title: a.lang.T("Abrir archivo Markdown"), DefaultDirectory: a.notesPath(),
			Filters: []runtime.FileFilter{
				{DisplayName: "Markdown", Pattern: "*.md;*.markdown;*.mdx;*.txt"},
				{DisplayName: a.lang.T("Todos los archivos"), Pattern: "*.*"},
			},
		})
		if err != nil || len(paths) == 0 {
			return nil, err
		}
		type opened struct {
			Path    string `json:"path"`
			Name    string `json:"name"`
			Content string `json:"content"`
		}
		out := []opened{}
		errs := []string{}
		for _, p := range paths {
			name := filepath.Base(p)
			res := files.ReadFile(p)
			if res.Success && res.Content != nil {
				out = append(out, opened{p, name, *res.Content})
			} else {
				errs = append(errs, name+": "+res.Error)
			}
		}
		return map[string]any{"files": out, "errors": errs}, nil
	})
	r.Handle("fs:listNotes", func(ipc.Args) (any, error) { return files.ListNotes(a.notesPath()), nil })
	r.Handle("fs:readFile", func(args ipc.Args) (any, error) { return files.ReadFile(args.Str(0)), nil })
	r.Handle("fs:writeFile", func(args ipc.Args) (any, error) { return files.WriteFile(args.Str(0), args.Str(1)), nil })
	r.Handle("fs:deleteFile", func(args ipc.Args) (any, error) { return files.DeleteFile(args.Str(0)), nil })
	r.Handle("fs:renameFile", func(args ipc.Args) (any, error) { return files.RenameFile(args.Str(0), args.Str(1)), nil })
	r.Handle("fs:getAppConfig", func(ipc.Args) (any, error) { return a.config(), nil })
	r.Handle("fs:saveAppConfig", func(args ipc.Args) (any, error) {
		var partial map[string]any
		args.Decode(0, &partial)
		return a.updateConfig(partial), nil
	})

	// --- File explorer ---
	r.Handle("tree:selectFolder", func(args ipc.Args) (any, error) {
		def := args.Str(0)
		if def == "" {
			def = a.notesPath()
		}
		dir, err := a.openDirectory(a.lang.T("Elegir carpeta"), def)
		if err != nil || dir == "" {
			return nil, err
		}
		return dir, nil
	})
	r.Handle("tree:list", func(args ipc.Args) (any, error) { return filetree.ListDir(args.Str(0)), nil })
	r.Handle("tree:gitStatus", func(args ipc.Args) (any, error) { return filetree.GitStatus(args.Str(0)), nil })
	r.Handle("tree:watch", func(args ipc.Args) (any, error) {
		return a.watcher.Watch("main", args.Str(0), func(c filetree.Change) { a.emit("tree:changed", c) }), nil
	})
	r.Handle("tree:unwatch", func(ipc.Args) (any, error) { return a.watcher.Unwatch("main"), nil })
	r.Handle("claude:installInfo", func(ipc.Args) (any, error) {
		return filetree.ClaudeInstallInfo(claude.ExecutableNow(), ""), nil
	})

	// --- Text to speech ---
	r.Handle("tts:speak", func(args ipc.Args) (any, error) {
		var req speech.Request
		args.Decode(0, &req)
		id := req.ID
		return a.speech.Speak(req, func(e speech.Event) {
			payload := map[string]any{"id": id, "type": e.Type}
			if e.Index != nil {
				payload["index"] = *e.Index
			}
			if e.Message != "" {
				payload["message"] = e.Message
			}
			a.emit("tts:event", payload)
		}), nil
	})
	r.Handle("tts:stop", func(ipc.Args) (any, error) { return a.speech.Stop(), nil })

	// --- Clipboard image -> temp PNG ---
	r.Handle("clipboard:saveImage", func(ipc.Args) (any, error) {
		if p := clipimg.SaveClipboardImage(); p != nil {
			return *p, nil
		}
		return nil, nil
	})

	// --- Terminals ---
	r.Handle("term:create", func(args ipc.Args) (any, error) {
		var o terminal.Options
		args.Decode(0, &o)
		return a.terms.Create(o, a.notesPath(), func(e terminal.Event) { a.emit("term:event", e) }), nil
	})
	r.On("term:write", func(args ipc.Args) { a.terms.Write(args.Str(0), args.Str(1)) })
	r.On("term:resize", func(args ipc.Args) { a.terms.Resize(args.Str(0), args.Int(1), args.Int(2)) })
	r.Handle("term:kill", func(args ipc.Args) (any, error) { return a.terms.Kill(args.Str(0)), nil })

	// --- Claude chat ---
	r.Handle("claude:start", func(args ipc.Args) (any, error) {
		var o claude.StartOptions
		args.Decode(0, &o)
		return a.chats.Start(o, a.accounts.ConfigDirFor(o.AccountID), a.notesPath(), func(e claude.Event) { a.emit("claude:event", e) }), nil
	})
	r.Handle("claude:send", func(args ipc.Args) (any, error) {
		var p claude.Payload
		args.Decode(1, &p)
		return a.chats.SendMessage(args.Str(0), p), nil
	})
	r.Handle("claude:respondPermission", func(args ipc.Args) (any, error) {
		var d claude.Decision
		args.Decode(2, &d)
		return a.chats.RespondPermission(args.Str(0), args.Str(1), d), nil
	})
	r.Handle("claude:interrupt", func(args ipc.Args) (any, error) { return a.chats.Interrupt(args.Str(0)), nil })
	r.Handle("claude:setPermissionMode", func(args ipc.Args) (any, error) { return a.chats.SetPermissionMode(args.Str(0), args.Str(1)), nil })
	r.Handle("claude:setModel", func(args ipc.Args) (any, error) { return a.chats.SetModel(args.Str(0), args.Str(1)), nil })
	r.Handle("claude:setEffort", func(args ipc.Args) (any, error) { return a.chats.SetEffort(args.Str(0), args.StrPtr(1)), nil })
	r.Handle("claude:stop", func(args ipc.Args) (any, error) { return a.chats.Stop(args.Str(0)), nil })
	r.Handle("claude:usage", func(args ipc.Args) (any, error) { return a.chats.Usage(args.Str(0)), nil })
	r.Handle("claude:title", func(args ipc.Args) (any, error) {
		if t := a.chats.Title(args.Str(0), args.Str(1)); t != nil {
			return *t, nil
		}
		return nil, nil
	})
	r.Handle("claude:history", func(args ipc.Args) (any, error) {
		return a.accounts.ReadHistory(args.Str(0), args.Str(1), 600), nil
	})
	r.Handle("claude:defaults", func(args ipc.Args) (any, error) {
		cwd := args.Str(1)
		if cwd == "" {
			cwd = a.notesPath()
		}
		return claude.ReadDefaults(a.accounts.ConfigDirFor(args.Str(0)), cwd, envpath.Current()), nil
	})

	// --- Claude accounts ---
	r.Handle("claudeAccounts:list", func(ipc.Args) (any, error) { return a.accounts.List(), nil })
	r.Handle("claudeAccounts:status", func(args ipc.Args) (any, error) { return a.accounts.Status(args.Str(0)), nil })
	r.Handle("claudeAccounts:usage", func(args ipc.Args) (any, error) { return a.accUsage.Usage(args.Str(0), args.Bool(1)), nil })
	r.Handle("claudeAccounts:logout", func(args ipc.Args) (any, error) {
		res := a.accounts.Logout(args.Str(0))
		a.accUsage.Invalidate(args.Str(0))
		return res, nil
	})
	r.Handle("claudeAccounts:add", func(args ipc.Args) (any, error) {
		acc, err := a.accounts.Add(args.Str(0))
		if err != nil {
			return nil, err
		}
		return acc, nil
	})
	r.Handle("claudeAccounts:rename", func(args ipc.Args) (any, error) { return a.accounts.Rename(args.Str(0), args.Str(1)), nil })
	r.Handle("claudeAccounts:remove", func(args ipc.Args) (any, error) {
		a.accUsage.Invalidate(args.Str(0))
		return a.accounts.Remove(args.Str(0)), nil
	})
	r.Handle("claudeAccounts:setActive", func(args ipc.Args) (any, error) { return a.accounts.SetActive(args.Str(0)), nil })
	r.Handle("claudeAccounts:loginCommand", func(args ipc.Args) (any, error) {
		a.accUsage.Invalidate(args.Str(0))
		if c := a.accounts.LoginCommand(args.Str(0)); c != nil {
			return *c, nil
		}
		return nil, nil
	})
	r.Handle("claudeAccounts:copySession", func(args ipc.Args) (any, error) {
		return a.accounts.CopySession(args.Str(0), args.Str(1), args.Str(2)), nil
	})

	// --- Export ---
	r.Handle("export:pdf", func(args ipc.Args) (any, error) {
		var o export.PdfOptions
		args.Decode(0, &o)
		return a.exporter.ExportPdf(o), nil
	})
	r.Handle("export:saveText", func(args ipc.Args) (any, error) {
		var o export.TextOptions
		args.Decode(0, &o)
		return a.exporter.SaveText(o), nil
	})

	// --- Codex ---
	r.Handle("codex:start", func(args ipc.Args) (any, error) {
		var o codex.StartOptions
		args.Decode(0, &o)
		return a.codex.Start(o, a.codexAccounts.HomeFor(o.AccountID), a.notesPath(), func(e codex.Event) { a.emit("codex:event", e) }), nil
	})
	r.Handle("codex:send", func(args ipc.Args) (any, error) {
		var p codex.Payload
		args.Decode(1, &p)
		return a.codex.SendMessage(args.Str(0), p), nil
	})
	r.Handle("codex:interrupt", func(args ipc.Args) (any, error) { return a.codex.Interrupt(args.Str(0)), nil })
	r.Handle("codex:setPermissionMode", func(args ipc.Args) (any, error) { return a.codex.SetPermissionMode(args.Str(0), args.Str(1)), nil })
	r.Handle("codex:setModel", func(args ipc.Args) (any, error) { return a.codex.SetModel(args.Str(0), args.Str(1)), nil })
	r.Handle("codex:setEffort", func(args ipc.Args) (any, error) { return a.codex.SetEffort(args.Str(0), args.StrPtr(1)), nil })
	r.Handle("codex:stop", func(args ipc.Args) (any, error) { return a.codex.Stop(args.Str(0)), nil })
	r.Handle("codex:history", func(args ipc.Args) (any, error) {
		return codex.ReadHistory(args.Str(0), a.codexAccounts.EnvFor(args.Str(1), envpath.Current()))
	})

	// --- Codex accounts (same shape as claudeAccounts:*) ---
	r.Handle("codexAccounts:list", func(ipc.Args) (any, error) { return a.codexAccounts.List(), nil })
	r.Handle("codexAccounts:status", func(args ipc.Args) (any, error) { return a.codexAccounts.Status(args.Str(0)), nil })
	r.Handle("codexAccounts:usage", func(args ipc.Args) (any, error) { return a.codexUsage.Usage(args.Str(0), args.Bool(1)), nil })
	r.Handle("codexAccounts:logout", func(args ipc.Args) (any, error) {
		res := a.codexAccounts.Logout(args.Str(0))
		a.codexUsage.Invalidate(args.Str(0))
		return res, nil
	})
	r.Handle("codexAccounts:add", func(args ipc.Args) (any, error) {
		acc, err := a.codexAccounts.Add(args.Str(0))
		if err != nil {
			return nil, err
		}
		return acc, nil
	})
	r.Handle("codexAccounts:rename", func(args ipc.Args) (any, error) { return a.codexAccounts.Rename(args.Str(0), args.Str(1)), nil })
	r.Handle("codexAccounts:remove", func(args ipc.Args) (any, error) {
		a.codexUsage.Invalidate(args.Str(0))
		return a.codexAccounts.Remove(args.Str(0)), nil
	})
	r.Handle("codexAccounts:setActive", func(args ipc.Args) (any, error) { return a.codexAccounts.SetActive(args.Str(0)), nil })
	r.Handle("codexAccounts:loginCommand", func(args ipc.Args) (any, error) {
		a.codexUsage.Invalidate(args.Str(0))
		if c := a.codexAccounts.LoginCommand(args.Str(0)); c != nil {
			return *c, nil
		}
		return nil, nil
	})
	r.Handle("codexAccounts:copySession", func(args ipc.Args) (any, error) {
		return a.codexAccounts.CopySession(args.Str(0), args.Str(1), args.Str(2)), nil
	})
	r.Handle("codex:loginCommand", func(ipc.Args) (any, error) { return a.codex.LoginCommand() })

	// --- Antigravity ---
	r.Handle("agy:start", func(args ipc.Args) (any, error) {
		var o agy.StartOptions
		args.Decode(0, &o)
		// Antigravity has one sign-in per computer: put this chat's account in place first
		if err := a.agyAccounts.Activate(o.AccountID, a.agy.RunningAccounts(o.ID)); err != nil {
			return agy.Result{Error: err.Error()}, nil
		}
		return a.agy.Start(o, a.notesPath(), func(e agy.Event) { a.emit("agy:event", e) }), nil
	})
	r.Handle("agy:send", func(args ipc.Args) (any, error) {
		var p agy.Payload
		args.Decode(1, &p)
		return a.agy.SendMessage(args.Str(0), p), nil
	})
	r.Handle("agy:respondPermission", func(args ipc.Args) (any, error) {
		var d agy.Decision
		args.Decode(2, &d)
		return a.agy.RespondPermission(args.Str(0), args.Str(1), d), nil
	})
	r.Handle("agy:interrupt", func(args ipc.Args) (any, error) { return a.agy.Interrupt(args.Str(0)), nil })
	r.Handle("agy:setPermissionMode", func(args ipc.Args) (any, error) { return a.agy.SetPermissionMode(args.Str(0), args.Str(1)), nil })
	r.Handle("agy:setModel", func(args ipc.Args) (any, error) { return a.agy.SetModel(args.Str(0), args.Str(1)), nil })
	r.Handle("agy:setEffort", func(args ipc.Args) (any, error) { return a.agy.SetEffort(args.Str(0), args.StrPtr(1)), nil })
	r.Handle("agy:stop", func(args ipc.Args) (any, error) { return a.agy.Stop(args.Str(0)), nil })
	// --- Antigravity accounts (same shape as claudeAccounts:*) ---
	r.Handle("agyAccounts:list", func(ipc.Args) (any, error) { return a.agyAccounts.List(), nil })
	r.Handle("agyAccounts:status", func(args ipc.Args) (any, error) { return a.agyAccounts.Status(args.Str(0)), nil })
	r.Handle("agyAccounts:logout", func(args ipc.Args) (any, error) { return a.agyAccounts.Logout(args.Str(0)), nil })
	r.Handle("agyAccounts:add", func(args ipc.Args) (any, error) {
		acc, err := a.agyAccounts.Add(args.Str(0))
		if err != nil {
			return nil, err
		}
		return acc, nil
	})
	r.Handle("agyAccounts:rename", func(args ipc.Args) (any, error) { return a.agyAccounts.Rename(args.Str(0), args.Str(1)), nil })
	r.Handle("agyAccounts:remove", func(args ipc.Args) (any, error) { return a.agyAccounts.Remove(args.Str(0)), nil })
	r.Handle("agyAccounts:setActive", func(args ipc.Args) (any, error) { return a.agyAccounts.SetActive(args.Str(0)), nil })
	r.Handle("agyAccounts:loginCommand", func(args ipc.Args) (any, error) {
		// args[1]: the chat asking, which moves to that account itself
		return a.agyAccounts.LoginCommand(args.Str(0), a.agy.RunningAccounts(args.Str(1)))
	})
	r.Handle("agyAccounts:copySession", func(args ipc.Args) (any, error) {
		return a.agyAccounts.CopySession(args.Str(0), args.Str(1), args.Str(2)), nil
	})
	r.Handle("agy:usage", func(args ipc.Args) (any, error) {
		return a.agyUsage.Usage(a.agy.ModelOf(args.Str(0)), args.Bool(1)), nil
	})

	// --- Orca Mobile ---
	r.Handle("mobile:status", func(ipc.Args) (any, error) { return a.mobileStatus(), nil })
	r.Handle("mobile:setEnabled", func(args ipc.Args) (any, error) {
		enabled := args.Bool(0)
		a.updateConfig(map[string]any{"mobileRemoteEnabled": enabled})
		st := a.mobileStatus()
		if enabled {
			if res := a.mobile.Start(mobile.DefaultPort); !res.Success {
				st = a.mobileStatus()
				st["error"] = res.Error
				return st, nil
			}
		} else {
			a.mobile.Stop()
		}
		return a.mobileStatus(), nil
	})
	r.Handle("mobile:createPairing", func(args ipc.Args) (any, error) {
		if !a.mobile.IsRunning() {
			return map[string]any{"success": false, "error": "Activa primero el acceso desde el móvil"}, nil
		}
		return a.mobile.CreatePairing(args.Str(0)), nil
	})
	r.Handle("mobile:revokeDevice", func(args ipc.Args) (any, error) { return a.mobile.RevokeDevice(args.Str(0)), nil })
	r.On("mobile:publishTabs", func(args ipc.Args) {
		var tabs []json.RawMessage
		args.Decode(0, &tabs)
		a.mobile.Mirror.PublishTabs(tabs)
	})
	r.On("mobile:publishChat", func(args ipc.Args) {
		var snap mobile.Snapshot
		if args.Decode(1, &snap) {
			a.mobile.Mirror.PublishChat(args.Str(0), &snap)
		}
	})
	r.On("mobile:publishNotes", func(args ipc.Args) {
		var notes []mobile.OpenNote
		args.Decode(0, &notes)
		a.mobile.PublishNotes(notes)
	})
	r.On("mobile:actionResult", func(args ipc.Args) {
		reqID := args.Int(0)
		var res map[string]any
		if !args.Decode(1, &res) {
			res = map[string]any{"success": false}
		}
		a.mobileMu.Lock()
		ch := a.mobilePending[reqID]
		delete(a.mobilePending, reqID)
		a.mobileMu.Unlock()
		if ch != nil {
			ch <- res
		}
	})

	// --- Updates ---
	r.Handle("update:getMode", func(ipc.Args) (any, error) {
		if a.updates != nil {
			return a.updates.Mode, nil
		}
		return a.updateMode(), nil
	})
	r.Handle("update:check", func(ipc.Args) (any, error) {
		if a.updates == nil {
			return map[string]any{"success": false}, nil
		}
		return a.updates.Check(true), nil
	})
	r.Handle("update:accept", func(ipc.Args) (any, error) {
		if a.updates == nil {
			return map[string]any{"success": false}, nil
		}
		return a.updates.Accept(), nil
	})
	r.Handle("update:install", func(ipc.Args) (any, error) {
		if a.updates == nil {
			return false, nil
		}
		return a.updates.Install(), nil
	})
}
