# 📜 Scrolljack

Scrolljack turns your `.wabbajack` files into readable modding guides: every mod, where to download it, which files it installs, and which FOMOD options were picked.

It's a single program with no dependencies. It runs a small local server and opens the UI in your browser. Nothing leaves your computer.

## Installation

Download the binary for your system from the [latest release](https://github.com/MuhammadUsamaAwan/scrolljack/releases/latest) and run it.

- **Windows:** `scrolljack-windows-amd64.exe`
- **Linux:** `scrolljack-linux-amd64` (`chmod +x` it first)
- **macOS:** `scrolljack-darwin-arm64` / `scrolljack-darwin-amd64`

Scrolljack opens `http://127.0.0.1:7878` in your default browser. Running it a second time just reopens the page. To stop it, use **Quit** in the top right, close the console window, or press `Ctrl+C`.

## Development

The only prerequisite is [Go 1.26+](https://go.dev/). No cgo, Node or Wails.

```bash
git clone https://github.com/MuhammadUsamaAwan/scrolljack.git
cd scrolljack
go run .          # start and open the browser
go test ./...     # run the tests
```

Build release binaries for every platform from any machine:

```bash
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o scrolljack.exe .
CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o scrolljack .
```

CI (`.github/workflows/release.yml`) builds every platform on each push to `main` and each PR; the binaries are downloadable from the run's **Artifacts**. To publish a release, push a tag:

```bash
git tag v0.2.0 && git push origin v0.2.0
```

Options:

| Flag | Default | |
|---|---|---|
| `-addr` | `127.0.0.1:7878` | Listen address (loopback only). Falls back to a free port if taken. |
| `-data` | `scrolljack-data` next to the executable | Where the library is stored. See [Data location](#data-location). |
| `-no-browser` | `false` | Don't open the browser on start. |

### Layout

| Path | |
|---|---|
| `main.go` | Flags, server start-up, browser launch |
| `internal/wabbajack` | Reads `.wabbajack` files and builds the guide index (profiles, mods, archives) |
| `internal/store` | SQLite library (pure Go, `modernc.org/sqlite`) |
| `internal/fomod` | FOMOD script parser and option detection |
| `internal/archive` | Walks zip / 7z / rar archives without extracting them |
| `internal/patch` | Applies Wabbajack's Octodiff patches |
| `internal/textdiff` | Line diff for patched text files |
| `internal/web` | HTTP handlers, HTML templates, CSS and JS (embedded in the binary) |

## How to use

1. **Import:** drop a `.wabbajack` file on the home page. Import takes seconds even for large lists. Or, to save disk space, open *Read from folders instead* and choose a folder in the dialog (such as Wabbajack's `downloaded_mod_lists`): every `.wabbajack` file in it is read in place instead of copied. The library follows the folder: new files are imported, files Wabbajack updates are re-imported, and deleted files leave the library.
2. **Browse:** open a modlist to see its details, download/install size, and links. Switch profiles if the list has several.
3. **Profile files:** view or download `modlist.txt`, `plugins.txt`, INIs and other profile files.
4. **Mods:** grouped by separator in Mod Organizer order. Search, hide disabled mods, expand/collapse all. Open a mod to see:
   - its download(s): file name, size, Nexus page / manual / mod manager links, direct URLs, manual download instructions, or the game file it's copied from;
   - its files, with the archive each file comes from. **Inline** files can be viewed or downloaded.
   - Wabbajack copies each file from *any* archive containing the same bytes, so a mod can pull a few files (empty plugins, shared textures) from archives that belong to other mods. Those are listed separately as *identical files from other mods' archives* and aren't counted as downloads for the mod.
5. **Patched files:** for a **patched** file, click *Apply patch* and choose the original file. Scrolljack checks it's the right source, applies the patch, verifies the result against the modlist's hash, and shows a diff for text files. Use xEdit / NifSkope for binary changes.
6. **Compare with archive:** choose the mod's downloaded archive (zip, 7z or rar) to see exactly what the modlist changed:
   - **Deleted** files the archive normally installs but the modlist removed, and **Replaced** files the modlist swapped for its own;
   - **Modified** (patched or converted) and **Added** files (author's own files, other archives, generated BSAs);
   - unchanged files and files never meant to be installed (unchosen installer options, readmes outside `Data`), collapsed.

   For FOMOD installers it also infers which options were picked by simulating the installer against the modlist's files. Each choice is labelled *certain*, *no effect* (every option installs the same files) or *unsure* (with the equally good alternatives listed). It warns if the archive isn't the exact one the modlist uses.
7. **Outside the mods folder:** files installed into the game root, `Stock Game`, tools, etc. are listed too.
8. **Export guide:** download the selected profile as a Markdown guide with every mod and its download links.

## Data location

Scrolljack is portable: it keeps its library in a `scrolljack-data` folder next to the executable, so you can move the folder or carry it on a USB stick. It keeps a copy of each dropped `.wabbajack` there and reads data from it as needed; files in linked folders aren't copied.

If that folder can't be used (the executable is somewhere read-only like `Program Files`, or it's a temporary `go run` build), Scrolljack falls back to `%AppData%\scrolljack` on Windows, `~/.config/scrolljack` on Linux, or `~/Library/Application Support/scrolljack` on macOS. The console prints which folder is in use. Pass `-data <folder>` to choose one yourself.

> Upgrading from 0.1.x: the library format changed, so re-import your modlists. You can delete the old `db.sqlite` and `modlists/` folder from the config folder listed above.
