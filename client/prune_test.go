package client

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func fetchInstallerSet(t *testing.T, root string, opts DownloadOptions, names []string, forbidden string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if forbidden != "" && filepath.Base(r.URL.Path) == forbidden {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Length", "4")
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, "data")
		}
	}))
	defer server.Close()
	var files []PlatformFile
	for _, name := range names {
		url := server.URL + "/" + name
		files = append(files, PlatformFile{Name: name, ManualURL: &url})
	}
	var platform Platform
	switch opts.Platform {
	case "mac":
		platform.Mac = files
	case "linux":
		platform.Linux = files
	default:
		platform.Windows = files
	}
	game := Game{Title: "Some Game", Downloads: []Downloadable{{Language: opts.Language, Platforms: platform}}}
	require.NoError(t, DownloadGameFiles(context.Background(), "token", game, root, opts, io.Discard))
}

func TestPruneCompletedInstallerSet(t *testing.T) {
	for _, tt := range []struct {
		name, platform, dir string
		old, new            []string
		romm, lutris        bool
	}{
		{"Windows multipart", "windows", "some-game/windows", []string{"setup_prey_12742273_(64bit)_(65935).exe", "setup_prey_12742273_(64bit)_(65935)-1.bin", "setup_prey_12742273_(64bit)_(65935)-2.bin"}, []string{"setup_prey_12742274_(64bit)_(65936).exe", "setup_prey_12742274_(64bit)_(65936)-1.bin"}, false, false},
		{"Linux", "linux", "linux/some-game", []string{"game_1.2.3_65935.sh"}, []string{"game_1.3.0_65936.sh"}, true, false},
		{"Mac", "mac", "some-game/gog", []string{"game_1.2.3_(65935).pkg"}, []string{"game_1.3.0_(65936).pkg"}, false, true},
		{"Archive", "linux", "some-game/linux", []string{"game_1.2.3.tar.gz"}, []string{"game_1.3.0.tar.gz"}, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			options := DownloadOptions{Language: "English", Platform: tt.platform, Threads: 2, RomMLayout: tt.romm, LutrisLayout: tt.lutris}
			fetchInstallerSet(t, root, options, tt.old, "")
			options.Cleanup = &InstallerCleanup{}
			fetchInstallerSet(t, root, options, tt.new, "")
			dir := filepath.Join(root, tt.dir)
			unmanaged := filepath.Join(dir, "game_1.0.0.tar.gz")
			require.NoError(t, os.WriteFile(unmanaged, []byte("mine"), 0600))
			removed, err := PruneOldInstallerVersions(root, "Some Game", options)
			require.NoError(t, err)
			require.Len(t, removed, len(tt.old))
			for _, name := range tt.old {
				require.NoFileExists(t, filepath.Join(dir, name))
			}
			for _, name := range tt.new {
				require.FileExists(t, filepath.Join(dir, name))
			}
			require.FileExists(t, unmanaged)
			entries, err := readFileManifest(filepath.Join(options.Cleanup.passes[0].dir, "files.json"))
			require.NoError(t, err)
			require.Len(t, entries, len(tt.new))
		})
	}
}

func TestPruneKeepsOldBuildUntilEveryNewPartArrives(t *testing.T) {
	root := t.TempDir()
	opts := DownloadOptions{Language: "English", Platform: "windows", Threads: 2, Resume: true}
	old := []string{"setup_game_1.0_(100).exe", "setup_game_1.0_(100)-1.bin"}
	newFiles := []string{"setup_game_2.0_(200).exe", "setup_game_2.0_(200)-1.bin"}
	fetchInstallerSet(t, root, opts, old, "")
	opts.Cleanup = &InstallerCleanup{}
	fetchInstallerSet(t, root, opts, newFiles, newFiles[1])
	removed, err := PruneOldInstallerVersions(root, "Some Game", opts)
	require.NoError(t, err)
	require.Empty(t, removed)
	for _, name := range old {
		require.FileExists(t, filepath.Join(root, "some-game", "windows", name))
	}
	opts.Cleanup = &InstallerCleanup{}
	fetchInstallerSet(t, root, opts, newFiles, "")
	removed, err = PruneOldInstallerVersions(root, "Some Game", opts)
	require.NoError(t, err)
	require.Len(t, removed, 2)
}

func TestPruneProtectsModifiedAndOtherLanguageFiles(t *testing.T) {
	root := t.TempDir()
	opts := DownloadOptions{Language: "Deutsch", Platform: "mac", Threads: 1, Flatten: true}
	fetchInstallerSet(t, root, opts, []string{"game_1.0.dmg"}, "")
	opts.Language = "English"
	fetchInstallerSet(t, root, opts, []string{"game_1.1.dmg"}, "")
	require.NoError(t, os.WriteFile(filepath.Join(root, "some-game", "game_1.1.dmg"), []byte("mine"), 0600))
	opts.Cleanup = &InstallerCleanup{}
	fetchInstallerSet(t, root, opts, []string{"game_1.2.dmg"}, "")
	removed, err := PruneOldInstallerVersions(root, "Some Game", opts)
	require.NoError(t, err)
	require.Empty(t, removed)
	for _, name := range []string{"game_1.0.dmg", "game_1.1.dmg", "game_1.2.dmg"} {
		require.FileExists(t, filepath.Join(root, "some-game", name))
	}
}

func TestInstallerReplacementIdentity(t *testing.T) {
	old := DownloadedFile{Path: "game_1_2_3_45678.sh", Installer: &InstallerInfo{Language: "English", Platform: "linux", Product: "Game", Version: "1.2.3"}}
	fresh := DownloadedFile{Path: "game_1_2_4_45679.sh", Installer: &InstallerInfo{Language: "English", Platform: "linux", Product: "Game", Version: "1.2.4"}}
	require.True(t, supersedes(fresh, old))
	require.False(t, supersedes(old, fresh))
	old.Installer.DLC = true
	require.False(t, supersedes(fresh, old))

	fresh.Path = "windows/setup_game_english_2.0.exe"
	fresh.Installer.Platform = "windows"
	require.True(t, supersedes(fresh, DownloadedFile{Path: "windows/setup_game_english_1.0.exe"}))
	require.False(t, supersedes(fresh, DownloadedFile{Path: "windows/setup_game_english_2.0.0.exe"}))
	fresh.Path = "windows/setup_game_2.0.exe"
	require.False(t, supersedes(fresh, DownloadedFile{Path: "windows/setup_game_1.0.exe"}))
	fresh.Path = "setup_game_1.1_(64bit)_(110).exe"
	old.Path = "setup_game_1.0_(32bit)_(100).exe"
	old.Installer = fresh.Installer
	require.False(t, supersedes(fresh, old))
}

func TestPruneProtectsSharedInstallerAfterResume(t *testing.T) {
	root := t.TempDir()
	opts := DownloadOptions{Language: "English", Platform: "mac", Threads: 1, Flatten: true, Resume: true}
	fetchInstallerSet(t, root, opts, []string{"game_1.0.dmg"}, "")
	opts.Language = "Deutsch"
	fetchInstallerSet(t, root, opts, []string{"game_1.0.dmg"}, "")
	opts.Language = "English"
	opts.Cleanup = &InstallerCleanup{}
	fetchInstallerSet(t, root, opts, []string{"game_2.0.dmg"}, "")
	removed, err := PruneOldInstallerVersions(root, "Some Game", opts)
	require.NoError(t, err)
	require.Empty(t, removed)
	require.FileExists(t, filepath.Join(root, "some-game", "game_1.0.dmg"))
}

func TestInstallerReplacementIdentity_RealGOGNames(t *testing.T) {
	w3Old := DownloadedFile{Path: "setup_the_witcher_3_wild_hunt_4.04_(64bit)_(65000).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "The Witcher 3", Version: "4.04"}}
	w3Hotfix := DownloadedFile{Path: "setup_the_witcher_3_wild_hunt_4.04a_(64bit)_(65100).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "The Witcher 3", Version: "4.04a"}}
	w3Redkit := DownloadedFile{Path: "setup_the_witcher_3_wild_hunt_4.04_redkit_update_(64bit)_(67000).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "The Witcher 3", Version: "4.04_redkit_update"}}
	require.True(t, supersedes(w3Hotfix, w3Old))
	require.True(t, supersedes(w3Redkit, w3Hotfix))
	require.False(t, supersedes(w3Old, w3Hotfix))

	nmsOld := DownloadedFile{Path: "setup_no_mans_sky_aquarius_5.12_(64bit)_(76427).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "No Man's Sky", Version: "5.12"}}
	nmsOldBin := DownloadedFile{Path: "setup_no_mans_sky_aquarius_5.12_(64bit)_(76427)-1.bin", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "No Man's Sky", Version: "5.12"}}
	nmsNew := DownloadedFile{Path: "setup_no_mans_sky_worlds_part_ii_5.55_(64bit)_(79651).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "No Man's Sky", Version: "5.55"}}
	require.True(t, supersedes(nmsNew, nmsOld))
	require.True(t, supersedes(nmsNew, nmsOldBin))

	terrariaOld := DownloadedFile{Path: "setup_terraria_1.4.4.9_(64bit)_(63770).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "Terraria", Version: "1.4.4.9"}}
	terrariaNew := DownloadedFile{Path: "setup_terraria_1.4.4.9_v2_(64bit)_(66000).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "Terraria", Version: "1.4.4.9_v2"}}
	require.True(t, supersedes(terrariaNew, terrariaOld))

	linuxOld := DownloadedFile{Path: "no_mans_sky_aquarius_5.12_76427.sh", Installer: &InstallerInfo{Language: "English", Platform: "linux", Product: "No Man's Sky", Version: "5.12"}}
	linuxNew := DownloadedFile{Path: "no_mans_sky_worlds_part_ii_5.55_79651.sh", Installer: &InstallerInfo{Language: "English", Platform: "linux", Product: "No Man's Sky", Version: "5.55"}}
	require.True(t, supersedes(linuxNew, linuxOld))

	patch := DownloadedFile{Path: "patch_the_witcher_3_wild_hunt_4.03_to_4.04_(64900).exe", Installer: &InstallerInfo{Language: "English", Platform: "windows", Product: "The Witcher 3", Version: "4.04"}}
	require.False(t, supersedes(w3Hotfix, patch))
}

func TestPruneWithResumeFlattenExtrasAndBundledDLC403(t *testing.T) {
	root := t.TempDir()
	gameDir := filepath.Join(root, "some-game")
	require.NoError(t, os.MkdirAll(gameDir, 0o755))

	// Seed a legacy pre-v0.5.2 manifest entry without Installer metadata and an
	// already-present extra on disk that is missing from files.json.
	oldName := "setup_game_1.0_(64bit)_(100).exe"
	require.NoError(t, os.WriteFile(filepath.Join(gameDir, oldName), []byte("old-bytes"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(gameDir, "manual.zip"), []byte("extra-bytes"), 0o600))
	require.NoError(t, saveFileManifest(filepath.Join(gameDir, "files.json"), []DownloadedFile{
		{Path: oldName, SizeBytes: 9, MD5: md5OfFile(filepath.Join(gameDir, oldName))},
	}))

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) == "dlc_bundled.exe" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Length", "4")
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, "data")
		}
	}))
	defer server.Close()

	newName := "setup_game_2.0_(64bit)_(200).exe"
	newURL := server.URL + "/" + newName
	extraURL := server.URL + "/manual.zip"
	dlcURL := server.URL + "/dlc_bundled.exe"
	game := Game{
		ID:    1,
		Title: "Some Game",
		Downloads: []Downloadable{{
			Language:  "English",
			Platforms: Platform{Windows: []PlatformFile{{Name: newName, ManualURL: &newURL}}},
		}},
		Extras: []Extra{{Name: "Manual", ManualURL: extraURL}},
		DLCs: []DLC{{
			Title: "Bundled DLC",
			ParsedDownloads: []Downloadable{{
				Language:  "English",
				Platforms: Platform{Windows: []PlatformFile{{Name: "dlc_bundled.exe", ManualURL: &dlcURL}}},
			}},
		}},
	}
	opts := DownloadOptions{
		Cleanup:  &InstallerCleanup{},
		Language: "English",
		Platform: "windows",
		Extras:   true,
		DLCs:     true,
		Resume:   true,
		Flatten:  true,
		Threads:  2,
	}
	require.NoError(t, DownloadGameFiles(context.Background(), "token", game, root, opts, io.Discard))

	// Simulate an interrupted/resumed legacy entry by running a second resumed pass
	// where the base installer is already on disk, then pruning against an older version.
	removed, err := PruneOldInstallerVersions(root, "Some Game", opts)
	require.NoError(t, err)
	// Old file had no Installer metadata and no language in prefix, so legacy guard keeps it;
	// now verify resuming the new installer upgrades a legacy entry and prunes a real older one.
	require.Empty(t, removed)

	// Now test the full resume upgrade: legacy files.json with English in name is upgraded on resume.
	root2 := t.TempDir()
	gameDir2 := filepath.Join(root2, "some-game")
	require.NoError(t, os.MkdirAll(gameDir2, 0o755))
	oldEnglish := "setup_some_game_english_1.0_(64bit)_(100).exe"
	newEnglish := "setup_some_game_english_2.0_(64bit)_(200).exe"
	require.NoError(t, os.WriteFile(filepath.Join(gameDir2, oldEnglish), []byte("old"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(gameDir2, newEnglish), []byte("data"), 0o600))
	require.NoError(t, saveFileManifest(filepath.Join(gameDir2, "files.json"), []DownloadedFile{
		{
			Path:      oldEnglish,
			SizeBytes: 3,
			MD5:       md5OfFile(filepath.Join(gameDir2, oldEnglish)),
			Installer: &InstallerInfo{GameID: 2, Product: "Some Game", Platform: "windows", Language: "English", Version: "1.0"},
		},
		{Path: newEnglish, SizeBytes: 4},
	}))

	newEnglishURL := server.URL + "/" + newEnglish
	game2 := Game{
		ID:    2,
		Title: "Some Game",
		Downloads: []Downloadable{{
			Language:  "English",
			Platforms: Platform{Windows: []PlatformFile{{Name: newEnglish, ManualURL: &newEnglishURL}}},
		}},
		Extras: []Extra{
			{Name: "Manual", ManualURL: extraURL},
			{Name: "Manual", ManualURL: extraURL}, // duplicate flattened extra must not block base pruning
		},
		DLCs: game.DLCs,
	}
	opts2 := DownloadOptions{
		Cleanup:  &InstallerCleanup{},
		Language: "English",
		Platform: "windows",
		Extras:   true,
		DLCs:     true,
		Resume:   true,
		Flatten:  true,
		Threads:  2,
	}
	require.NoError(t, DownloadGameFiles(context.Background(), "token", game2, root2, opts2, io.Discard))
	removed2, err := PruneOldInstallerVersions(root2, "Some Game", opts2)
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(root2, "some-game", oldEnglish)}, removed2)
	require.NoFileExists(t, filepath.Join(gameDir2, oldEnglish))
	require.FileExists(t, filepath.Join(gameDir2, newEnglish))
}

func TestPruneRomMLayoutWithExtrasAndMultiLanguagePass(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "4")
		if r.Method != http.MethodHead {
			_, _ = io.WriteString(w, "data")
		}
	}))
	defer server.Close()

	root := t.TempDir()
	oldURL := server.URL + "/setup_game_1.0_(64bit)_(100).exe"
	newURL := server.URL + "/setup_game_2.0_(64bit)_(200).exe"
	extraURL := server.URL + "/soundtrack.zip"

	oldGame := Game{
		ID:    3,
		Title: "Some Game",
		Downloads: []Downloadable{
			{Language: "English", Platforms: Platform{Windows: []PlatformFile{{Name: "setup_game_1.0_(64bit)_(100).exe", ManualURL: &oldURL}}}},
			{Language: "Deutsch", Platforms: Platform{Windows: []PlatformFile{{Name: "setup_game_1.0_(64bit)_(100).exe", ManualURL: &oldURL}}}},
		},
		Extras: []Extra{{Name: "Soundtrack", ManualURL: extraURL}},
	}
	for _, lang := range []string{"English", "Deutsch"} {
		require.NoError(t, DownloadGameFiles(context.Background(), "token", oldGame, root, DownloadOptions{
			Language: lang, Platform: "windows", Extras: true, RomMLayout: true, Threads: 1,
		}, io.Discard))
	}

	newGame := Game{
		ID:    3,
		Title: "Some Game",
		Downloads: []Downloadable{
			{Language: "English", Platforms: Platform{Windows: []PlatformFile{{Name: "setup_game_2.0_(64bit)_(200).exe", ManualURL: &newURL}}}},
			{Language: "Deutsch", Platforms: Platform{Windows: []PlatformFile{{Name: "setup_game_2.0_(64bit)_(200).exe", ManualURL: &newURL}}}},
		},
		Extras: []Extra{{Name: "Soundtrack", ManualURL: extraURL}},
	}
	cleanup := &InstallerCleanup{}
	for _, lang := range []string{"English", "Deutsch"} {
		require.NoError(t, DownloadGameFiles(context.Background(), "token", newGame, root, DownloadOptions{
			Cleanup: cleanup, Language: lang, Platform: "windows", Extras: true, RomMLayout: true, Threads: 1,
		}, io.Discard))
	}
	// Shared files across languages must not fail confirmation on the second pass;
	// the shared 1.0 installer stays protected because both languages shared it.
	removed, err := PruneOldInstallerVersions(root, "Some Game", DownloadOptions{
		Cleanup: cleanup, Platform: "windows", RomMLayout: true,
	})
	require.NoError(t, err)
	require.Empty(t, removed)
}
