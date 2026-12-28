package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRecommendModel(t *testing.T) {
	gb := int64(1 << 30)
	models := []SetupModel{
		{Name: "ds4", SizeBytes: 81 * gb},
		{Name: "small-vision", SizeBytes: 5 * gb, Vision: true},
		{Name: "big-vision", SizeBytes: 18 * gb, Vision: true},
		{Name: "huge-vision", SizeBytes: 70 * gb, Vision: true},
		{Name: "text", SizeBytes: 20 * gb},
	}
	if got := recommendModel(models, 128*gb); models[got].Name != "huge-vision" {
		t.Fatalf("128 GB: got %s", models[got].Name)
	}
	if got := recommendModel(models, 32*gb); models[got].Name != "big-vision" {
		t.Fatalf("32 GB: got %s", models[got].Name)
	}
	if got := recommendModel(models, 16*gb); models[got].Name != "small-vision" {
		t.Fatalf("16 GB: got %s", models[got].Name)
	}
	text := []SetupModel{{Name: "a", SizeBytes: 4 * gb}, {Name: "b", SizeBytes: 9 * gb}}
	if got := recommendModel(text, 16*gb); text[got].Name != "b" {
		t.Fatalf("text only: got %s", text[got].Name)
	}
	if got := recommendModel([]SetupModel{{Name: "x", SizeBytes: 100 * gb}}, 16*gb); got != -1 {
		t.Fatalf("nothing fits: got %d", got)
	}
}

func TestSetupAdvice(t *testing.T) {
	gb := int64(1 << 30)
	none := SetupStatus{Recommended: -1, RAMBytes: 128 * gb, Engines: []SetupEngine{{Kind: "lmstudio"}}}
	if a := setupAdvice(none); !strings.Contains(a, "lmstudio.ai") {
		t.Fatalf("nothing installed: %q", a)
	}
	notRunning := SetupStatus{Recommended: -1, RAMBytes: 128 * gb, Engines: []SetupEngine{{Kind: "lmstudio", Installed: true}}}
	if a := setupAdvice(notRunning); !strings.Contains(a, "not running") {
		t.Fatalf("not running: %q", a)
	}
	empty := SetupStatus{Recommended: -1, RAMBytes: 128 * gb, Engines: []SetupEngine{{Kind: "lmstudio", Installed: true, Running: true}}}
	if a := setupAdvice(empty); !strings.Contains(a, "Qwen3.8 27B") {
		t.Fatalf("no models, lots of memory: %q", a)
	}
	textOnly := SetupStatus{Recommended: 0, Models: []SetupModel{{Name: "t"}}, Engines: []SetupEngine{{Installed: true, Running: true}}}
	if a := setupAdvice(textOnly); !strings.Contains(a, "Pilot") {
		t.Fatalf("text only: %q", a)
	}
	good := SetupStatus{Recommended: 0, Models: []SetupModel{{Name: "v", Vision: true}}, Engines: []SetupEngine{{Installed: true, Running: true}}}
	if a := setupAdvice(good); a != "" {
		t.Fatalf("all good should have no advice: %q", a)
	}
}

func TestMigrationV8(t *testing.T) {
	fresh := normalizeSettings(DefaultSettings())
	if fresh.SetupDone || fresh.ShowAdvanced {
		t.Fatalf("new install: setupDone %v showAdvanced %v", fresh.SetupDone, fresh.ShowAdvanced)
	}
	if len(fresh.Pilot.NeverApps) == 0 {
		t.Fatal("new install should have a never-touch list")
	}
	old := DefaultSettings()
	old.Version = 7
	up := normalizeSettings(old)
	if !up.SetupDone || !up.ShowAdvanced {
		t.Fatalf("upgrade: setupDone %v showAdvanced %v", up.SetupDone, up.ShowAdvanced)
	}
	// A user who emptied the list keeps it empty.
	up.Pilot.NeverApps = []string{}
	if again := normalizeSettings(up); len(again.Pilot.NeverApps) != 0 {
		t.Fatal("an emptied never-touch list came back")
	}
	// Choices made after the upgrade stick.
	up.ShowAdvanced = false
	if again := normalizeSettings(up); again.ShowAdvanced {
		t.Fatal("turning advanced off didn't stick")
	}
}

func TestOpenAtLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	if appBundle("/Users/x/go/bin/owlbright") != "" {
		t.Fatal("a dev build has no app bundle")
	}
	exe := "/Applications/Owlbright.app/Contents/MacOS/Owlbright"
	if b := appBundle(exe); b != "/Applications/Owlbright.app" {
		t.Fatalf("bundle %q", b)
	}
	if err := applyOpenAtLogin(true, "/tmp/owlbright"); err == nil {
		t.Fatal("dev build should refuse")
	}
	if err := applyOpenAtLogin(true, exe); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(home, "Library", "LaunchAgents", loginLabel+".plist"))
	if err != nil || !strings.Contains(string(b), "<string>/Applications/Owlbright.app</string>") || !strings.Contains(string(b), "<string>-g</string>") {
		t.Fatalf("plist: %v %s", err, b)
	}
	if err := applyOpenAtLogin(false, exe); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(loginAgentPath()); !os.IsNotExist(err) {
		t.Fatal("login item not removed")
	}
	if err := applyOpenAtLogin(false, exe); err != nil {
		t.Fatal("removing twice should be fine")
	}
}

func TestVideoEdition(t *testing.T) {
	defs := mediaToolDefs()
	has := false
	for _, d := range defs {
		has = has || d.Name == toolVideo
	}
	if has != videoEdition || isMediaTool(toolVideo) != videoEdition {
		t.Fatalf("video tool offered=%v, edition=%v", has, videoEdition)
	}
	if allMediaToolDefs()[len(allMediaToolDefs())-1].Name != toolVideo {
		t.Fatal("the video tool must stay last in allMediaToolDefs")
	}
}

func TestDs4RemembersOnOff(t *testing.T) {
	if DefaultSettings().Server.AutoStart {
		t.Fatal("ds4 must not start with the app by default")
	}
	old := DefaultSettings()
	old.Version = 8
	old.Server.AutoStart = true
	if normalizeSettings(old).Server.AutoStart {
		t.Fatal("upgrading should start with ds4 off")
	}
	a := newTestApp(t)
	a.rememberServerOn(true)
	if !a.GetSettings().Server.AutoStart {
		t.Fatal("starting ds4 should remember on")
	}
	a.rememberServerOn(false)
	if a.GetSettings().Server.AutoStart {
		t.Fatal("stopping ds4 should remember off")
	}
	// Once migrated, the remembered value is kept across loads.
	a.rememberServerOn(true)
	again, err := a.store.LoadSettings()
	if err != nil || !again.Server.AutoStart {
		t.Fatalf("not kept: %v %v", again.Server.AutoStart, err)
	}
}

func TestFixMissingModels(t *testing.T) {
	st := DefaultSettings()
	st.ActiveEndpoint, st.ActiveModel = "lmstudio", "qwen/qwen3.8-27b"
	st.Pilot.EndpointID, st.Pilot.Model, st.Pilot.FastModel = "lmstudio", "qwen/qwen3.8-27b", "qwen/qwen3.8-8b"
	for i := range st.Endpoints {
		if st.Endpoints[i].ID == "lmstudio" {
			st.Endpoints[i].Model = "qwen/qwen3.8-27b"
		}
	}
	got, changed := fixMissingModels(st, "lmstudio", []string{"qwen4-35b-a3b-mlx"}, "qwen4-35b-a3b-mlx")
	if !changed || got.ActiveModel != "qwen4-35b-a3b-mlx" || got.Pilot.Model != "" || got.Pilot.FastModel != "auto" {
		t.Fatalf("not fixed: %+v %+v", got.ActiveModel, got.Pilot)
	}
	// Models that are still installed are left alone.
	st.ActiveModel, st.Pilot.Model = "qwen4-35b-a3b-mlx", "lmstudio-community/qwen4-35b-a3b-mlx"
	st.Pilot.FastModel = "auto"
	for i := range st.Endpoints {
		st.Endpoints[i].Model = ""
	}
	if _, changed := fixMissingModels(st, "lmstudio", []string{"qwen4-35b-a3b-mlx"}, "qwen4-35b-a3b-mlx"); changed {
		t.Fatal("changed settings that were fine")
	}
	// Other endpoints aren't touched.
	st.ActiveEndpoint, st.ActiveModel = "ds4", "something"
	st.Pilot.EndpointID, st.Pilot.Model = "ds4", "something"
	if _, changed := fixMissingModels(st, "lmstudio", []string{"qwen4-35b-a3b-mlx"}, "qwen4-35b-a3b-mlx"); changed {
		t.Fatal("touched another endpoint")
	}
}
