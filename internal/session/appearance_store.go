package session

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/prasenjeet-symon/ogcode/internal/db"
)

// UI theme modes. The mode is a machine-wide preference stored in the GLOBAL
// config DB: "system" follows the operating system, "light" and "dark" pin the
// interface regardless. Any other value (including an empty one) reads back as
// "system", so an unknown stored value can never leave the UI without a theme.
const (
	ThemeModeSystem = "system"
	ThemeModeLight  = "light"
	ThemeModeDark   = "dark"
)

// NormalizeThemeMode collapses a caller-supplied mode to one of the three known
// values, defaulting to "system".
func NormalizeThemeMode(mode string) string {
	switch mode {
	case ThemeModeLight, ThemeModeDark:
		return mode
	default:
		return ThemeModeSystem
	}
}

// GetThemeMode returns the stored UI theme mode, defaulting to "system" when no
// row exists or the store is unavailable.
func GetThemeMode(database *db.DB) (string, error) {
	if database == nil {
		return ThemeModeSystem, nil
	}
	var mode string
	err := database.QueryRow(`SELECT theme_mode FROM ui_prefs WHERE id = 1`).Scan(&mode)
	if err == sql.ErrNoRows {
		return ThemeModeSystem, nil
	}
	if err != nil {
		return "", fmt.Errorf("get theme mode: %w", err)
	}
	return NormalizeThemeMode(mode), nil
}

// SetThemeMode upserts the singleton UI-preferences row.
func SetThemeMode(database *db.DB, mode string) error {
	if database == nil {
		return nil
	}
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, theme_mode, time_updated)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			theme_mode   = excluded.theme_mode,
			time_updated = excluded.time_updated
	`, NormalizeThemeMode(mode), Now())
	if err != nil {
		return fmt.Errorf("set theme mode: %w", err)
	}
	return nil
}

// GetCompactTurns reports whether the transcript folds each turn's tool calls
// into one activity line. It shares the machine-wide ui_prefs row with the theme
// mode, so it applies to the whole install and defaults to on.
func GetCompactTurns(database *db.DB) (bool, error) {
	if database == nil {
		return true, nil
	}
	var on int
	err := database.QueryRow(`SELECT compact_turns FROM ui_prefs WHERE id = 1`).Scan(&on)
	if err == sql.ErrNoRows {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("get compact turns: %w", err)
	}
	return on != 0, nil
}

// SetCompactTurns upserts the singleton UI-preferences row, leaving the theme
// mode (a different column) untouched.
func SetCompactTurns(database *db.DB, on bool) error {
	if database == nil {
		return nil
	}
	value := 0
	if on {
		value = 1
	}
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, compact_turns, time_updated)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			compact_turns = excluded.compact_turns,
			time_updated  = excluded.time_updated
	`, value, Now())
	if err != nil {
		return fmt.Errorf("set compact turns: %w", err)
	}
	return nil
}

// GetDefaultShazam reports the Shazam mode a NEW session starts in: the last
// toggle anywhere wins (the permission-default convention), and with nothing
// stored it is off — compact_context offered automatically. It shares the
// machine-wide ui_prefs row with the theme mode and compact-turns switch.
func GetDefaultShazam(database *db.DB) (bool, error) {
	if database == nil {
		return false, nil
	}
	var on int
	err := database.QueryRow(`SELECT session_shazam FROM ui_prefs WHERE id = 1`).Scan(&on)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("get default shazam: %w", err)
	}
	return on != 0, nil
}

// SetDefaultShazam upserts the singleton UI-preferences row's session_shazam
// column, leaving the theme mode and compact-turns switch untouched.
func SetDefaultShazam(database *db.DB, on bool) error {
	if database == nil {
		return nil
	}
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, session_shazam, time_updated)
		VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			session_shazam = excluded.session_shazam,
			time_updated   = excluded.time_updated
	`, boolToInt(on), Now())
	if err != nil {
		return fmt.Errorf("set default shazam: %w", err)
	}
	return nil
}

// BackgroundModelPref holds the machine-wide model override for behind-the-scenes
// LLM calls (title generation, turn memory summary, context compaction, command
// risk assessment, intent tool matching, auto-indexing, deep search, memory
// recall, and task sub-agents). Empty Model means inherit from the active session.
type BackgroundModelPref struct {
	Model      string `json:"model"`
	ProviderID string `json:"providerId"`
}

// GetBackgroundModel returns the stored background-tasks model preference, or
// an empty preference (meaning "inherit from active session") when unset.
func GetBackgroundModel(database *db.DB) (BackgroundModelPref, error) {
	if database == nil {
		return BackgroundModelPref{}, nil
	}
	var pref BackgroundModelPref
	err := database.QueryRow(`SELECT background_model, background_provider FROM ui_prefs WHERE id = 1`).
		Scan(&pref.Model, &pref.ProviderID)
	if err == sql.ErrNoRows {
		return BackgroundModelPref{}, nil
	}
	if err != nil {
		return BackgroundModelPref{}, fmt.Errorf("get background model: %w", err)
	}
	pref.Model = strings.TrimSpace(pref.Model)
	pref.ProviderID = strings.TrimSpace(pref.ProviderID)
	if pref.Model == "" {
		pref.ProviderID = ""
	}
	return pref, nil
}

// SetBackgroundModel upserts the machine-wide background-tasks model preference
// on the singleton ui_prefs row. Passing an empty model clears the override so
// behind-the-scenes calls inherit from the active session.
func SetBackgroundModel(database *db.DB, model, providerID string) error {
	if database == nil {
		return nil
	}
	model = strings.TrimSpace(model)
	providerID = strings.TrimSpace(providerID)
	if model == "" {
		providerID = ""
	}
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, background_model, background_provider, time_updated)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			background_model    = excluded.background_model,
			background_provider = excluded.background_provider,
			time_updated        = excluded.time_updated
	`, model, providerID, Now())
	if err != nil {
		return fmt.Errorf("set background model: %w", err)
	}
	return nil
}

// ImageModelPref holds the machine-wide model override for one-shot image
// analysis (the analyze_image tool). The session model often cannot see
// images at all, so this names a vision-capable model even though the call is
// made on the session's behalf. Empty Model means inherit from the active
// session.
type ImageModelPref struct {
	Model      string `json:"model"`
	ProviderID string `json:"providerId"`
}

// GetImageModel returns the stored image-analysis model preference, or an
// empty preference (meaning "inherit from active session") when unset. Read
// errors are returned rather than swallowed.
func GetImageModel(database *db.DB) (ImageModelPref, error) {
	if database == nil {
		return ImageModelPref{}, nil
	}
	var pref ImageModelPref
	err := database.QueryRow(`SELECT image_model, image_provider FROM ui_prefs WHERE id = 1`).
		Scan(&pref.Model, &pref.ProviderID)
	if err == sql.ErrNoRows {
		return ImageModelPref{}, nil
	}
	if err != nil {
		return ImageModelPref{}, fmt.Errorf("get image model: %w", err)
	}
	pref.Model = strings.TrimSpace(pref.Model)
	pref.ProviderID = strings.TrimSpace(pref.ProviderID)
	if pref.Model == "" {
		pref.ProviderID = ""
	}
	return pref, nil
}

// SetImageModel upserts the machine-wide image-analysis model preference on
// the singleton ui_prefs row. Passing an empty model clears the override so
// analyze_image inherits from the active session.
func SetImageModel(database *db.DB, model, providerID string) error {
	if database == nil {
		return nil
	}
	model = strings.TrimSpace(model)
	providerID = strings.TrimSpace(providerID)
	if model == "" {
		providerID = ""
	}
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, image_model, image_provider, time_updated)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			image_model    = excluded.image_model,
			image_provider = excluded.image_provider,
			time_updated   = excluded.time_updated
	`, model, providerID, Now())
	if err != nil {
		return fmt.Errorf("set image model: %w", err)
	}
	return nil
}

// Audio engines for the analyze_audio tool (machine-wide, ui_prefs). The
// engine is which model hears a recording: a native audio-input LLM that
// reasons over the sound itself, or a dedicated speech-to-text model behind
// POST /audio/transcriptions. "auto" is native-first with a pre-flight STT
// fallback for files the native model cannot take (see agent.RunAudioSession).
const (
	AudioEngineAuto       = "auto"
	AudioEngineNative     = "native"
	AudioEngineTranscribe = "transcribe"
)

// NormalizeAudioEngine collapses a caller-supplied engine to one of the three
// known values, defaulting to "auto" — the NormalizeThemeMode pattern, so a
// hand-edited or stale row can never wedge the audio tool.
func NormalizeAudioEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case AudioEngineNative:
		return AudioEngineNative
	case AudioEngineTranscribe:
		return AudioEngineTranscribe
	default:
		return AudioEngineAuto
	}
}

// AudioPrefs holds the machine-wide audio-analysis settings for the
// analyze_audio tool: which engine runs by default and the model each engine
// uses. An empty model/provider pair means "auto" for that engine — the
// native engine falls back to the session model when it takes audio and then
// to the first audio model any provider serves; transcription falls back to
// the first Transcriber provider's transcription model.
type AudioPrefs struct {
	Engine             string `json:"engine"`
	AudioModel         string `json:"audioModel"`
	AudioProvider      string `json:"audioProvider"`
	TranscriptionModel string `json:"transcriptionModel"`
	TranscriptionProv  string `json:"transcriptionProvider"`
}

// GetAudioPrefs returns the stored audio preferences, or the zero preference
// (engine "auto", both pickers unset) when no ui_prefs row exists. Read errors
// are returned rather than swallowed, like GetImageModel.
func GetAudioPrefs(database *db.DB) (AudioPrefs, error) {
	if database == nil {
		return AudioPrefs{Engine: AudioEngineAuto}, nil
	}
	var pref AudioPrefs
	err := database.QueryRow(`SELECT audio_engine, audio_model, audio_provider, transcription_model, transcription_provider FROM ui_prefs WHERE id = 1`).
		Scan(&pref.Engine, &pref.AudioModel, &pref.AudioProvider, &pref.TranscriptionModel, &pref.TranscriptionProv)
	if err == sql.ErrNoRows {
		return AudioPrefs{Engine: AudioEngineAuto}, nil
	}
	if err != nil {
		return AudioPrefs{}, fmt.Errorf("get audio prefs: %w", err)
	}
	pref.normalize()
	return pref, nil
}

// SetAudioPrefs upserts the whole audio section on the singleton ui_prefs
// row. The section saves together from one settings screen, so the write is
// all-or-nothing: a rejected save (the route validates first) persists
// nothing. An empty model clears that engine's picker back to auto.
func SetAudioPrefs(database *db.DB, pref AudioPrefs) error {
	if database == nil {
		return nil
	}
	pref.normalize()
	_, err := database.Exec(`
		INSERT INTO ui_prefs (id, audio_engine, audio_model, audio_provider, transcription_model, transcription_provider, time_updated)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			audio_engine             = excluded.audio_engine,
			audio_model              = excluded.audio_model,
			audio_provider           = excluded.audio_provider,
			transcription_model      = excluded.transcription_model,
			transcription_provider   = excluded.transcription_provider,
			time_updated             = excluded.time_updated
	`, pref.Engine, pref.AudioModel, pref.AudioProvider, pref.TranscriptionModel, pref.TranscriptionProv, Now())
	if err != nil {
		return fmt.Errorf("set audio prefs: %w", err)
	}
	return nil
}

// normalize trims every field, collapses the engine to a known value, and
// drops a provider whose model was cleared — the row shape GetImageModel and
// GetBackgroundModel return.
func (p *AudioPrefs) normalize() {
	p.Engine = NormalizeAudioEngine(p.Engine)
	p.AudioModel = strings.TrimSpace(p.AudioModel)
	p.AudioProvider = strings.TrimSpace(p.AudioProvider)
	p.TranscriptionModel = strings.TrimSpace(p.TranscriptionModel)
	p.TranscriptionProv = strings.TrimSpace(p.TranscriptionProv)
	if p.AudioModel == "" {
		p.AudioProvider = ""
	}
	if p.TranscriptionModel == "" {
		p.TranscriptionProv = ""
	}
}
