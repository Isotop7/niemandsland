package server

import (
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"

	"niemandsland/internal/fsutil"
	"niemandsland/internal/workout"
)

type workoutRow struct {
	workout.Summary
	JSON    string
	TotalMS int64
	Meta    string
}

type workoutsListData struct {
	Workouts []workoutRow
	// Saved is set after an import so the browser clears the file input.
	Saved bool
	// Note confirms a save; Error reports a failed import; Warning names
	// stored files that could not be read.
	Note    string
	Error   string
	Warning string
}

func workoutRowOf(sum workout.Summary, json string) workoutRow {
	steps := fmt.Sprintf("%d steps", sum.Steps)
	if sum.Steps == 1 {
		steps = "1 step"
	}
	meta := steps
	if sum.MaxWatt > 0 {
		peak := fmt.Sprintf("peak %d W", int(math.Round(sum.MaxWatt)))
		if sum.MaxPercent > 0 {
			peak += fmt.Sprintf(" · %.0f %% FTP", sum.MaxPercent)
		}
		meta += " · " + peak
	}
	return workoutRow{Summary: sum, JSON: json, TotalMS: int64(sum.Seconds) * 1000, Meta: meta}
}

func (s *Server) workoutsList(saved bool, note, failure string) workoutsListData {
	listing, err := s.workouts.ListDetailed()
	if err != nil {
		s.log.Printf("list workouts: %v", err)
		return workoutsListData{Note: note, Error: "Saved workouts could not be listed."}
	}
	items := make([]skippedItem, len(listing.Skipped))
	for i, sk := range listing.Skipped {
		items[i] = skippedItem{ID: sk.ID, Reason: sk.Reason}
	}
	rows := make([]workoutRow, 0, len(listing.Workouts))
	for _, sum := range listing.Workouts {
		json := ""
		if w, gerr := s.workouts.Get(sum.ID); gerr == nil {
			json = w.ClientJSON()
		}
		rows = append(rows, workoutRowOf(sum, json))
	}
	return workoutsListData{
		Workouts: rows,
		Saved:    saved,
		Note:     note,
		Error:    failure,
		Warning:  skippedWarning("workout", items),
	}
}

func (s *Server) renderWorkouts(w http.ResponseWriter, data workoutsListData) {
	s.render(w, "workouts_list", data)
}

func (s *Server) handleWorkoutsList(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	s.renderWorkouts(w, s.workoutsList(false, "", ""))
}

// handleWorkoutCreate imports a .zwo file into the library. Percentages are
// resolved against the FTP from Settings; a workout without percentages needs
// no FTP. The list answers with a note so the form clears and the new entry
// appears in place.
func (s *Server) handleWorkoutCreate(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, workout.MaxZwoBytes+64<<10)
	//nolint:gosec // G120: the body is capped by MaxBytesReader above and the memory limit is set.
	if err := r.ParseMultipartForm(workout.MaxZwoBytes + 64<<10); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) || strings.Contains(strings.ToLower(err.Error()), "too large") {
			s.renderWorkouts(w, s.workoutsList(false, "", "The file is larger than 256 kB."))
			return
		}
		s.renderWorkouts(w, s.workoutsList(false, "", "Choose a .zwo workout file to import."))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	file, header, err := r.FormFile("file")
	if err != nil {
		s.renderWorkouts(w, s.workoutsList(false, "", "Choose a .zwo workout file to import."))
		return
	}
	defer func() { _ = file.Close() }()
	if !strings.EqualFold(filepath.Ext(header.Filename), ".zwo") {
		s.renderWorkouts(w, s.workoutsList(false, "", "Import a .zwo workout file."))
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, workout.MaxZwoBytes+1))
	if err != nil {
		s.log.Printf("read workout upload: %v", err)
		s.renderWorkouts(w, s.workoutsList(false, "", "The uploaded file could not be read."))
		return
	}
	if len(data) > workout.MaxZwoBytes {
		s.renderWorkouts(w, s.workoutsList(false, "", "The file is larger than 256 kB."))
		return
	}
	set, _ := s.loadSettings()
	parsed, err := workout.Parse(data, set.FTPW)
	if err != nil {
		s.renderWorkouts(w, s.workoutsList(false, "", sentence(err.Error())))
		return
	}
	if parsed.Name == "" {
		stem := strings.TrimSuffix(filepath.Base(header.Filename), filepath.Ext(header.Filename))
		name, cerr := fsutil.CleanName(stem)
		if cerr != nil {
			name = "Imported workout"
		}
		parsed.Name = name
	}
	if err := s.workouts.Save(parsed); err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("save workout: installed without durable sync: %v", err)
		} else {
			s.log.Printf("save workout: %v", err)
			s.renderWorkouts(w, s.workoutsList(false, "", "The workout could not be saved."))
			return
		}
	}
	s.renderWorkouts(w, s.workoutsList(true, "Saved as "+parsed.Name+".", ""))
}

func (s *Server) handleWorkoutDelete(w http.ResponseWriter, r *http.Request) {
	if !requireHTMX(w, r) {
		return
	}
	if err := s.workouts.Delete(r.PathValue("id")); err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("delete workout: installed without durable sync: %v", err)
		} else {
			if !errors.Is(err, workout.ErrNotFound) {
				s.log.Printf("delete workout: %v", err)
			}
			s.renderWorkouts(w, s.workoutsList(false, "That workout no longer exists.", ""))
			return
		}
	}
	s.renderWorkouts(w, s.workoutsList(false, "", ""))
}
