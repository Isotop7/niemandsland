package server

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"niemandsland/internal/favourites"
	"niemandsland/internal/fsutil"
	"niemandsland/internal/ride"
	"niemandsland/internal/routes"
	"niemandsland/internal/settings"
	"niemandsland/internal/workout"
)

// Limits for an uploaded backup archive: the compressed upload, the number
// of entries, one entry's uncompressed size and the total uncompressed size.
// They are variables so tests can shrink them instead of building a bomb.
var (
	maxBackupArchive = int64(128 << 20)
	maxBackupEntries = 10_000
	maxBackupEntry   = int64(64 << 20)
	maxBackupTotal   = int64(256 << 20)
)

// The archive carries a manifest so an import can tell a Niemandsland
// backup from an arbitrary ZIP and refuse a format version it does not know.
const (
	manifestName     = "manifest.json"
	backupFormat     = "niemandsland-backup"
	backupVersion    = 1
	maxBackupVersion = 1

	// exportIncompleteName is written by the export when it had to stop
	// mid-stream; the import refuses such archives with the recorded reason.
	exportIncompleteName = "EXPORT-INCOMPLETE.txt"
)

// backupManifest is the manifest.json entry of a backup archive.
type backupManifest struct {
	Format     string `json:"format"`
	Version    int    `json:"version"`
	App        string `json:"app,omitempty"`
	ExportedAt string `json:"exportedAt,omitempty"`
}

type backupReport struct {
	Summary  string
	Skipped  []string
	Error    string
	Routes   *routesListData
	Rides    *ridesListData
	Workouts *workoutsListData
	Boot     string
	Settings bool
}

// validBackupName accepts only the archive entries the export writes:
// rides at the root as <id>.fit, <id>.json and <id>.trace.json, routes under
// routes/<id>.json, workouts under workouts/<id>.json, the manifest.json,
// favourites.json and settings.json files, and the informational skipped.txt
// listing. Anything else, including paths that try to climb out of the
// archive, is refused.
//
// EXPORT-INCOMPLETE.txt is deliberately not accepted here; it is detected
// earlier in handleBackupImport and rejected with the recorded reason.
func validBackupName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	if path.Clean(name) != name {
		return false
	}
	if name == manifestName || name == "skipped.txt" || name == "favourites.json" || name == "settings.json" {
		return true
	}
	for _, prefix := range []string{"routes/", "workouts/"} {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			if !strings.HasSuffix(rest, ".json") {
				return false
			}
			return fsutil.ValidID(strings.TrimSuffix(rest, ".json"))
		}
	}
	if strings.Contains(name, "/") {
		return false
	}
	for _, ext := range []string{".trace.json", ".fit", ".json"} {
		if id, ok := strings.CutSuffix(name, ext); ok {
			return fsutil.ValidID(id)
		}
	}
	return false
}

// handleBackupImport restores routes, workouts, rides, favourites and settings
// from a ZIP archive like the one handleRidesExport writes. The archive layout
// is checked up front and any entry outside the expected names, too many
// entries, or too much uncompressed data rejects the whole upload before a
// single file is written. Valid entries are merged into the stores; the
// stored files win, and every skipped entry is reported.
func (s *Server) handleBackupImport(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBackupArchive+(1<<20))

	tmp, err := os.CreateTemp("", ".import-*.zip")
	if err != nil {
		s.log.Printf("import backup: %v", err)
		s.render(w, "backup_report", backupReport{Error: "The backup could not be received."})
		return
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	mr, err := r.MultipartReader()
	if err != nil {
		_ = tmp.Close()
		s.render(w, "backup_report", backupReport{Error: "Choose a backup ZIP file to import."})
		return
	}
	found := false
	for {
		part, perr := mr.NextPart()
		if errors.Is(perr, io.EOF) {
			break
		}
		if perr != nil {
			_ = tmp.Close()
			var tooBig *http.MaxBytesError
			if errors.As(perr, &tooBig) {
				s.rejectBackup(w, "the archive is too large")
				return
			}
			s.rejectBackup(w, "the upload could not be read")
			return
		}
		if part.FormName() != "file" || part.FileName() == "" {
			continue
		}
		n, copyErr := io.Copy(tmp, io.LimitReader(part, maxBackupArchive+1))
		_ = part.Close()
		closeErr := tmp.Close()
		if copyErr != nil {
			var tooBig *http.MaxBytesError
			if errors.As(copyErr, &tooBig) {
				s.rejectBackup(w, "the archive is too large")
				return
			}
			s.rejectBackup(w, "the upload could not be read")
			return
		}
		if closeErr != nil {
			s.rejectBackup(w, "the upload could not be read")
			return
		}
		if n > maxBackupArchive {
			s.rejectBackup(w, "the archive is too large")
			return
		}
		found = true
		break
	}
	if !found {
		_ = tmp.Close()
		s.render(w, "backup_report", backupReport{Error: "Choose a backup ZIP file to import."})
		return
	}

	zr, err := zip.OpenReader(tmpName)
	if err != nil {
		s.rejectBackup(w, "the file is not a valid ZIP archive")
		return
	}
	defer func() { _ = zr.Close() }()

	// An archive the export had to abandon mid-stream carries a marker
	// entry. Refuse it up front with the reason the export recorded,
	// rather than a confusing "unexpected entry" from the name check.
	for _, f := range zr.File {
		if f.Name == exportIncompleteName {
			rc, err := f.Open()
			if err != nil {
				s.rejectBackup(w, "the archive is incomplete")
				return
			}
			data, err := io.ReadAll(io.LimitReader(rc, 4096))
			_ = rc.Close()
			if err != nil {
				s.rejectBackup(w, "the archive is incomplete")
				return
			}
			reason := strings.TrimSpace(string(data))
			if reason == "" {
				reason = "the export did not finish"
			}
			// The marker is attacker-controlled; cap the display length
			// so a malicious archive can't produce a huge error message.
			// Truncate by runes, not bytes, to avoid splitting multi-byte
			// UTF-8 characters.
			runes := []rune(reason)
			if len(runes) > 200 {
				reason = string(runes[:200]) + "…"
			}
			s.rejectBackup(w, "the archive is incomplete: "+reason)
			return
		}
	}

	files := make(map[string]*zip.File, len(zr.File))
	if len(zr.File) > maxBackupEntries {
		s.rejectBackup(w, fmt.Sprintf("the archive holds more than %d entries", maxBackupEntries))
		return
	}
	var total int64
	for _, f := range zr.File {
		name := f.Name
		if !validBackupName(name) {
			s.rejectBackup(w, fmt.Sprintf("unexpected archive entry %q", name))
			return
		}
		if f.FileInfo().IsDir() {
			s.rejectBackup(w, fmt.Sprintf("unexpected archive entry %q", name))
			return
		}
		if _, dup := files[name]; dup {
			s.rejectBackup(w, fmt.Sprintf("duplicate archive entry %q", name))
			return
		}
		if f.UncompressedSize64 > uint64(maxBackupEntry) { //nolint:gosec // maxBackupEntry is a fixed positive limit.
			s.rejectBackup(w, fmt.Sprintf("entry %q is too large", name))
			return
		}
		// The header can claim any size; read the entry to measure it
		// before anything is written.
		rc, err := f.Open()
		if err != nil {
			s.rejectBackup(w, fmt.Sprintf("entry %q could not be read", name))
			return
		}
		n, err := io.Copy(io.Discard, io.LimitReader(rc, maxBackupEntry+1))
		_ = rc.Close()
		if err != nil {
			s.rejectBackup(w, fmt.Sprintf("entry %q could not be read", name))
			return
		}
		if n > maxBackupEntry {
			s.rejectBackup(w, fmt.Sprintf("entry %q is too large", name))
			return
		}
		total += n
		if total > maxBackupTotal {
			s.rejectBackup(w, "the archive expands to more data than the limit")
			return
		}
		files[name] = f
	}

	read := func(name string) ([]byte, error) {
		f, ok := files[name]
		if !ok {
			// Callers construct names from files map keys or check
			// existence first, so this is an internal error, not a
			// malformed archive.
			return nil, fmt.Errorf("internal: archive entry %q missing from validated set", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer func() { _ = rc.Close() }()
		data, err := io.ReadAll(io.LimitReader(rc, maxBackupEntry+1))
		if err != nil {
			return nil, err
		}
		// The validation loop already measured every entry; a result at
		// the limit means the entry grew between measurement and read.
		if int64(len(data)) > maxBackupEntry {
			return nil, fmt.Errorf("entry %q exceeds size limit", name)
		}
		return data, nil
	}

	// The manifest is optional so archives written before it existed still
	// import; when present it must name this application and a version the
	// importer knows. A mismatch rejects the archive before anything is
	// written.
	if _, ok := files[manifestName]; ok {
		data, err := read(manifestName)
		if err != nil {
			s.rejectBackup(w, "the manifest could not be read")
			return
		}
		var m backupManifest
		if err := json.Unmarshal(data, &m); err != nil {
			s.rejectBackup(w, "the manifest is not valid JSON")
			return
		}
		if m.Format != backupFormat {
			s.rejectBackup(w, "the file is not a Niemandsland backup")
			return
		}
		if m.Version < 1 || m.Version > maxBackupVersion {
			s.rejectBackup(w, fmt.Sprintf("the backup format version %d is not supported", m.Version))
			return
		}
	}

	plan, skipped := s.planBackup(files, read)
	report := backupReport{Skipped: skipped}
	if err := s.applyBackup(r.Context(), &report, plan); err != nil {
		s.log.Printf("import backup: %v", err)
		// Rollback undid every write, but the skip reasons collected during
		// planning and the failed apply are still useful to the user.
		skipped := report.Skipped
		report = backupReport{Error: "The backup could not be restored. Nothing was changed.", Skipped: skipped}
	}
	s.render(w, "backup_report", report)
}

func (s *Server) rejectBackup(w http.ResponseWriter, reason string) {
	msg := "The backup was rejected: " + reason + "."
	s.render(w, "backup_report", backupReport{Error: sentence(msg)})
}

// importStep runs between the writes of an import so a test can inject a
// storage failure partway through and check the rollback. For rides it fires
// before ride.Store.Import validates, so a test injecting a failure at a ride
// step triggers even for rides that Import would skip as invalid.
var importStep = func(name string) error { return nil }

// backupPlan holds the parsed archive contents that an import is about
// to merge into the stores. Routes, workouts, favourites and settings are
// validated during planning; rides are validated by ride.Store.Import at
// write time. Nothing is written until the whole archive has been parsed and
// checked.
type backupPlan struct {
	routes   []*routes.Route
	workouts []*workout.Workout
	rides    []plannedRide
	favs     []favourites.Favourite
	hasFavs  bool
	settings *settings.Settings
}

type plannedRide struct {
	id    string
	meta  []byte
	fit   []byte
	trace []byte
}

// planBackup parses the archive entries without writing anything, returning
// the items to merge and the report lines for the skipped ones. Routes,
// workouts, favourites and settings are validated here; rides are validated
// later by ride.Store.Import, which applyBackup calls for each planned ride.
func (s *Server) planBackup(files map[string]*zip.File, read func(string) ([]byte, error)) (backupPlan, []string) {
	var (
		plan    backupPlan
		skipped []string
	)
	addSkipped := func(format string, args ...any) {
		skipped = append(skipped, fmt.Sprintf(format, args...))
	}

	// Routes: one full route file per ID.
	var routeIDs []string
	for name := range files {
		if rest, ok := strings.CutPrefix(name, "routes/"); ok {
			routeIDs = append(routeIDs, strings.TrimSuffix(rest, ".json"))
		}
	}
	sort.Strings(routeIDs)
	for _, id := range routeIDs {
		name := "routes/" + id + ".json"
		data, err := read(name)
		if err != nil {
			addSkipped("route %s: could not be read", id)
			continue
		}
		var rt routes.Route
		if err := json.Unmarshal(data, &rt); err != nil {
			addSkipped("route %s: invalid JSON", id)
			continue
		}
		if rt.ID != id {
			addSkipped("route %s: ID does not match its file name", id)
			continue
		}
		if err := rt.Validate(); err != nil {
			addSkipped("route %s: %s", id, reasonFor(err))
			continue
		}
		plan.routes = append(plan.routes, &rt)
	}

	// Workouts: one full workout file per ID.
	var workoutIDs []string
	for name := range files {
		if rest, ok := strings.CutPrefix(name, "workouts/"); ok {
			workoutIDs = append(workoutIDs, strings.TrimSuffix(rest, ".json"))
		}
	}
	sort.Strings(workoutIDs)
	for _, id := range workoutIDs {
		name := "workouts/" + id + ".json"
		data, err := read(name)
		if err != nil {
			addSkipped("workout %s: could not be read", id)
			continue
		}
		var wk workout.Workout
		if err := json.Unmarshal(data, &wk); err != nil {
			addSkipped("workout %s: invalid JSON", id)
			continue
		}
		if wk.ID != id {
			addSkipped("workout %s: ID does not match its file name", id)
			continue
		}
		if err := wk.Validate(); err != nil {
			addSkipped("workout %s: %s", id, reasonFor(err))
			continue
		}
		plan.workouts = append(plan.workouts, &wk)
	}

	// Rides: the summary, FIT file and optional trace sidecar share an ID.
	// The root files manifest.json, favourites.json, settings.json and
	// skipped.txt end in .json too, but their stems are not IDs, so only
	// valid ride IDs are collected.
	rideFiles := map[string]map[string]string{}
	for name := range files {
		if strings.Contains(name, "/") {
			continue
		}
		id := ""
		kind := ""
		for _, c := range []struct{ ext, kind string }{
			{".trace.json", "trace"}, {".fit", "fit"}, {".json", "meta"},
		} {
			if rest, ok := strings.CutSuffix(name, c.ext); ok {
				id, kind = rest, c.kind
				break
			}
		}
		if id == "" || !ride.ValidID(id) {
			continue
		}
		if rideFiles[id] == nil {
			rideFiles[id] = map[string]string{}
		}
		rideFiles[id][kind] = name
	}
	rideIDs := make([]string, 0, len(rideFiles))
	for id := range rideFiles {
		rideIDs = append(rideIDs, id)
	}
	sort.Strings(rideIDs)
	for _, id := range rideIDs {
		metaName, hasMeta := rideFiles[id]["meta"]
		fitName, hasFit := rideFiles[id]["fit"]
		if !hasMeta || !hasFit {
			addSkipped("ride %s: incomplete files", id)
			continue
		}
		meta, err := read(metaName)
		if err != nil {
			addSkipped("ride %s: could not be read", id)
			continue
		}
		fitData, err := read(fitName)
		if err != nil {
			addSkipped("ride %s: could not be read", id)
			continue
		}
		var traceData []byte
		if traceName, ok := rideFiles[id]["trace"]; ok {
			traceData, err = read(traceName)
			if err != nil {
				addSkipped("ride %s: could not be read", id)
				continue
			}
		}
		plan.rides = append(plan.rides, plannedRide{id: id, meta: meta, fit: fitData, trace: traceData})
	}

	// Favourites: items are validated one by one by the store during the
	// merge, because a single bad place must not cost the rest.
	if _, ok := files["favourites.json"]; ok {
		data, err := read("favourites.json")
		if err != nil {
			addSkipped("favourites.json: could not be read")
		} else if err := json.Unmarshal(data, &plan.favs); err != nil {
			addSkipped("favourites.json: invalid JSON")
		} else {
			plan.hasFavs = true
		}
	}

	// Settings: validated through the same range and destination rules as
	// the settings form before they replace the stored ones. Restoring the
	// settings a backup already matches is not a change and stays unreported.
	// The current-settings snapshot is taken here but Save happens later in
	// applyBackup; a concurrent form save between the two would make the
	// comparison stale. Acceptable for a single-user app — the import wins.
	if _, ok := files["settings.json"]; ok {
		data, err := read("settings.json")
		if err != nil {
			addSkipped("settings.json: could not be read")
		} else if current, loadErr := s.settings.Load(); errors.Is(loadErr, settings.ErrCorrupt) {
			addSkipped("settings.json: the saved settings are corrupt; reset them first")
		} else {
			set, derr := settings.Decode(data)
			if derr != nil {
				reason := "settings are invalid"
				var inv *settings.InvalidError
				if errors.As(derr, &inv) && inv.Problem != "" {
					reason = inv.Problem
				} else if errors.Is(derr, settings.ErrCorrupt) {
					reason = "settings.json is not valid JSON"
				}
				addSkipped("settings.json: %s", reason)
			} else if destErr := settings.CheckDestination(set.BRouterURL, s.cfg.AllowPrivateBRouter); destErr != nil {
				addSkipped("settings.json: %s", destErr.Error())
			} else if loadErr != nil || current != set {
				plan.settings = &set
			}
		}
	}
	return plan, skipped
}

// fileSnapshot remembers a small file so a failed import can put it back.
type fileSnapshot struct {
	path    string
	data    []byte
	existed bool
}

func snapshotFile(path string) (fileSnapshot, error) {
	data, err := os.ReadFile(path) //nolint:gosec // path is built from the fixed data file names.
	if err != nil {
		if os.IsNotExist(err) {
			return fileSnapshot{path: path}, nil
		}
		return fileSnapshot{}, err
	}
	return fileSnapshot{path: path, data: data, existed: true}, nil
}

func (f fileSnapshot) restore() error {
	if !f.existed {
		if err := os.Remove(f.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return fsutil.WriteAtomic(f.path, f.data)
}

// applyBackup writes the planned entries into the stores. Each store refuses
// to overwrite an existing entry, so an import only ever adds routes and
// rides; favourites and settings are merged or replaced. If a write fails
// partway or the request is cancelled, every change made so far is undone
// so the data directory is left as it was.
//
// In each write loop, ctx.Err() is checked before importStep. Cancellation
// takes priority over test-injected failures; in production importStep is
// nil so the ordering is invisible, and in tests the context is never
// cancelled so importStep fires as expected.
func (s *Server) applyBackup(ctx context.Context, report *backupReport, plan backupPlan) error {
	var undo []func() error
	rollback := func() {
		for i := len(undo) - 1; i >= 0; i-- {
			if err := undo[i](); err != nil {
				s.log.Printf("rollback backup import: %v", err)
			}
		}
	}

	routesN := 0
	for _, rt := range plan.routes {
		if err := ctx.Err(); err != nil {
			rollback()
			return err
		}
		if err := importStep("route " + rt.ID); err != nil {
			rollback()
			return err
		}
		err := s.routes.Import(rt)
		switch {
		case errors.Is(err, routes.ErrExists):
			report.Skipped = append(report.Skipped, fmt.Sprintf("route %s: already stored", rt.ID))
			continue
		case err != nil && fsutil.Installed(err):
			s.log.Printf("import route %s: installed without durable sync: %v", rt.ID, err)
		case err != nil:
			if errors.Is(err, routes.ErrInvalid) {
				report.Skipped = append(report.Skipped, fmt.Sprintf("route %s: %s", rt.ID, reasonFor(err)))
				continue
			}
			s.log.Printf("import route %s: %v", rt.ID, err)
			rollback()
			return err
		}
		id := rt.ID
		undo = append(undo, func() error { return s.routes.Delete(id) })
		routesN++
	}

	workoutsN := 0
	for _, wk := range plan.workouts {
		if err := ctx.Err(); err != nil {
			rollback()
			return err
		}
		if err := importStep("workout " + wk.ID); err != nil {
			rollback()
			return err
		}
		err := s.workouts.Import(wk)
		switch {
		case errors.Is(err, workout.ErrExists):
			report.Skipped = append(report.Skipped, fmt.Sprintf("workout %s: already stored", wk.ID))
			continue
		case err != nil && fsutil.Installed(err):
			s.log.Printf("import workout %s: installed without durable sync: %v", wk.ID, err)
		case err != nil:
			s.log.Printf("import workout %s: %v", wk.ID, err)
			rollback()
			return err
		}
		id := wk.ID
		undo = append(undo, func() error { return s.workouts.Delete(id) })
		workoutsN++
	}

	ridesN := 0
	for _, pl := range plan.rides {
		if err := ctx.Err(); err != nil {
			rollback()
			return err
		}
		if err := importStep("ride " + pl.id); err != nil {
			rollback()
			return err
		}
		err := s.rides.Import(pl.id, pl.meta, pl.fit, pl.trace)
		switch {
		case errors.Is(err, ride.ErrExists):
			report.Skipped = append(report.Skipped, fmt.Sprintf("ride %s: already stored", pl.id))
			continue
		case err != nil && fsutil.Installed(err):
			s.log.Printf("import ride %s: installed without durable sync: %v", pl.id, err)
		case err != nil:
			if errors.Is(err, ride.ErrInvalid) {
				report.Skipped = append(report.Skipped, fmt.Sprintf("ride %s: %s", pl.id, reasonFor(err)))
				continue
			}
			s.log.Printf("import ride %s: %v", pl.id, err)
			rollback()
			return err
		}
		id := pl.id
		undo = append(undo, func() error { return s.rides.Delete(id) })
		ridesN++
	}

	favsN := 0
	if plan.hasFavs {
		if err := ctx.Err(); err != nil {
			rollback()
			return err
		}
		if err := importStep("favourites.json"); err != nil {
			rollback()
			return err
		}
		before, snapErr := snapshotFile(filepath.Join(s.cfg.DataDir, "favourites.json"))
		if snapErr != nil {
			s.log.Printf("import favourites: %v", snapErr)
			rollback()
			return snapErr
		}
		added, skipped, err := s.favourites.Import(plan.favs)
		for _, sk := range skipped {
			report.Skipped = append(report.Skipped, fmt.Sprintf("favourite %s: %s", sk.Name, sk.Reason))
		}
		switch {
		case err != nil && fsutil.Installed(err):
			s.log.Printf("import favourites: installed without durable sync: %v", err)
			undo = append(undo, before.restore)
			favsN += added
		case err != nil:
			if errors.Is(err, favourites.ErrCorrupt) {
				report.Skipped = append(report.Skipped, "favourites.json: the stored favourites file could not be read")
			} else {
				s.log.Printf("import favourites: %v", err)
				rollback()
				return err
			}
		default:
			if added > 0 {
				undo = append(undo, before.restore)
			}
			favsN += added
		}
	}

	if plan.settings != nil {
		if err := ctx.Err(); err != nil {
			rollback()
			return err
		}
		if err := importStep("settings.json"); err != nil {
			rollback()
			return err
		}
		before, snapErr := snapshotFile(filepath.Join(s.cfg.DataDir, "settings.json"))
		if snapErr != nil {
			s.log.Printf("import settings: %v", snapErr)
			rollback()
			return snapErr
		}
		serr := s.settings.Save(*plan.settings)
		switch {
		case serr != nil && fsutil.Installed(serr):
			s.log.Printf("import settings: installed without durable sync: %v", serr)
			undo = append(undo, before.restore)
			report.Settings = true
			report.Boot = s.bootJSON(*plan.settings)
		case serr != nil:
			s.log.Printf("import settings: %v", serr)
			rollback()
			return serr
		default:
			undo = append(undo, before.restore)
			report.Settings = true
			report.Boot = s.bootJSON(*plan.settings)
		}
	}

	var parts []string
	if routesN > 0 {
		parts = append(parts, plural(routesN, "route"))
	}
	if ridesN > 0 {
		parts = append(parts, plural(ridesN, "ride"))
	}
	if workoutsN > 0 {
		parts = append(parts, plural(workoutsN, "workout"))
	}
	if favsN > 0 {
		parts = append(parts, plural(favsN, "favourite"))
	}
	if report.Settings {
		parts = append(parts, "settings")
	}
	if len(parts) == 0 {
		report.Summary = "Nothing was imported."
	} else {
		report.Summary = "Imported " + joinWords(parts) + "."
	}
	if len(parts) > 0 {
		mode := s.displayUnits()
		routesList := s.routesList(mode, true)
		ridesList := s.ridesList(mode, true)
		report.Routes = &routesList
		report.Rides = &ridesList
	}
	if workoutsN > 0 {
		workoutsList := s.workoutsList("", "")
		workoutsList.OOB = true
		report.Workouts = &workoutsList
	}
	return nil
}

// reasonFor trims internal prefixes from an error message for the report.
func reasonFor(err error) string {
	msg := err.Error()
	for _, prefix := range []string{"invalid ride: ", "invalid route: "} {
		msg = strings.TrimPrefix(msg, prefix)
	}
	return msg
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func joinWords(parts []string) string {
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return parts[0]
	case 2:
		return parts[0] + " and " + parts[1]
	default:
		return strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1]
	}
}
