package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"time"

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
	// OOB marks the fragment for an htmx out-of-band swap, used when a
	// backup import adds workouts to the library.
	OOB bool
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

func (s *Server) workoutsList(note, failure string) workoutsListData {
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
		rows = append(rows, workoutRowOf(sum, listing.JSON[sum.ID]))
	}
	return workoutsListData{
		Workouts: rows,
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
	s.renderWorkouts(w, s.workoutsList("", ""))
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
			s.renderWorkouts(w, s.workoutsList("", "The file is larger than 256 kB."))
			return
		}
		s.renderWorkouts(w, s.workoutsList("", "Choose a .zwo workout file to import."))
		return
	}
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	file, header, err := r.FormFile("file")
	if err != nil {
		s.renderWorkouts(w, s.workoutsList("", "Choose a .zwo workout file to import."))
		return
	}
	defer func() { _ = file.Close() }()
	if !strings.EqualFold(filepath.Ext(header.Filename), ".zwo") {
		s.renderWorkouts(w, s.workoutsList("", "Import a .zwo workout file."))
		return
	}
	data, err := io.ReadAll(io.LimitReader(file, workout.MaxZwoBytes+1))
	if err != nil {
		s.log.Printf("read workout upload: %v", err)
		s.renderWorkouts(w, s.workoutsList("", "The uploaded file could not be read."))
		return
	}
	if len(data) > workout.MaxZwoBytes {
		s.renderWorkouts(w, s.workoutsList("", "The file is larger than 256 kB."))
		return
	}
	set, _ := s.loadSettings()
	parsed, err := workout.Parse(data, set.FTPW)
	if err != nil {
		s.renderWorkouts(w, s.workoutsList("", sentence(err.Error())))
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
			s.renderWorkouts(w, s.workoutsList("", "The workout could not be saved."))
			return
		}
	}
	s.renderWorkouts(w, s.workoutsList("Saved as "+parsed.Name+".", ""))
}

// decodeWorkoutJSON reads a workout JSON payload with the same body cap as
// the .zwo upload. It answers the error itself and returns false when the
// payload could not be read.
func decodeWorkoutJSON(w http.ResponseWriter, r *http.Request, out *workout.Workout) bool {
	r.Body = http.MaxBytesReader(w, r.Body, workout.MaxZwoBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(out); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSONError(w, http.StatusBadRequest, "The workout is larger than 256 kB.")
		} else {
			writeJSONError(w, http.StatusBadRequest, "The workout data could not be read.")
		}
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "The workout data could not be read.")
		return false
	}
	return true
}

// handleWorkoutBuild stores a workout created in the app's builder. The
// browser resolves % FTP targets against the settings before sending, so
// the payload is a plain workout and Validate applies the same rules as
// the .zwo parser. The server assigns the ID and the creation time.
func (s *Server) handleWorkoutBuild(w http.ResponseWriter, r *http.Request) {
	var in workout.Workout
	if !decodeWorkoutJSON(w, r, &in) {
		return
	}
	in.ID = ""
	in.CreatedAt = time.Time{}
	if err := in.Validate(); err != nil {
		writeJSONError(w, http.StatusBadRequest, sentence(err.Error()))
		return
	}
	if err := s.workouts.Save(&in); err != nil {
		if fsutil.Installed(err) {
			s.log.Printf("save workout: installed without durable sync: %v", err)
		} else {
			s.log.Printf("save workout: %v", err)
			writeJSONError(w, http.StatusInternalServerError, "The workout could not be saved.")
			return
		}
	}
	writeJSON(w, http.StatusCreated, &in)
}

// handleWorkoutUpdate replaces a stored workout with the builder's
// payload. The path ID wins over any ID in the body; the store keeps the
// original creation time.
func (s *Server) handleWorkoutUpdate(w http.ResponseWriter, r *http.Request) {
	var in workout.Workout
	if !decodeWorkoutJSON(w, r, &in) {
		return
	}
	in.ID = r.PathValue("id")
	if err := in.Validate(); err != nil {
		writeJSONError(w, http.StatusBadRequest, sentence(err.Error()))
		return
	}
	if err := s.workouts.Update(&in); err != nil {
		if errors.Is(err, workout.ErrNotFound) {
			writeJSONError(w, http.StatusNotFound, "That workout no longer exists.")
			return
		}
		if fsutil.Installed(err) {
			s.log.Printf("update workout: installed without durable sync: %v", err)
		} else {
			s.log.Printf("update workout: %v", err)
			writeJSONError(w, http.StatusInternalServerError, "The workout could not be saved.")
			return
		}
	}
	writeJSON(w, http.StatusOK, &in)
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
			s.renderWorkouts(w, s.workoutsList("That workout no longer exists.", ""))
			return
		}
	}
	s.renderWorkouts(w, s.workoutsList("", ""))
}
