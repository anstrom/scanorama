package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

const envPrefix = "SCANORAMA_"

// envNames holds the variables that do not follow the
// SCANORAMA_<SECTION>_<KEY> pattern, by dotted config key.
var envNames = map[string]string{
	"daemon.pid_file": "SCANORAMA_PID_FILE",
	"daemon.work_dir": "SCANORAMA_WORK_DIR",
	"daemon.user":     "SCANORAMA_USER",
	"daemon.group":    "SCANORAMA_GROUP",

	"database.host":               "SCANORAMA_DB_HOST",
	"database.port":               "SCANORAMA_DB_PORT",
	"database.database":           "SCANORAMA_DB_NAME",
	"database.username":           "SCANORAMA_DB_USER",
	"database.password":           "SCANORAMA_DB_PASSWORD",
	"database.ssl_mode":           "SCANORAMA_DB_SSLMODE",
	"database.max_open_conns":     "SCANORAMA_DB_MAX_OPEN_CONNS",
	"database.max_idle_conns":     "SCANORAMA_DB_MAX_IDLE_CONNS",
	"database.conn_max_lifetime":  "SCANORAMA_DB_CONN_MAX_LIFETIME",
	"database.conn_max_idle_time": "SCANORAMA_DB_CONN_MAX_IDLE_TIME",
}

// envName returns the environment variable for a dotted config key.
func envName(key string) string {
	if name, ok := envNames[key]; ok {
		return name
	}
	return envPrefix + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))
}

// envSetting is a config setting whose environment variable is set.
type envSetting struct {
	key   string
	name  string
	field reflect.Value // the setting inside the Config being loaded
	value reflect.Value // the variable's value, converted to the field's type
	err   error         // why the variable's value does not fit the setting
}

// applyEnv stores the value of every set SCANORAMA_* variable that belongs to
// a setting in cfg. An empty variable counts as not set. It returns what it
// stored, for resolveEnv to compare once the config file has been read, and
// the variables it could not convert, for resolveInvalidEnv.
func applyEnv(cfg *Config) (settings, invalid []envSetting) {
	walkEnvFields(reflect.ValueOf(cfg).Elem(), "", func(key string, field reflect.Value) {
		name := envName(key)
		raw := os.Getenv(name)
		if raw == "" {
			return
		}
		value, err := parseEnvValue(raw, field.Type())
		if err != nil {
			invalid = append(invalid, envSetting{key: key, name: name, field: field, err: err})
			return
		}
		switch {
		case oidcSecretSources[key] != "":
			// Stored after the file is read, see resolveOIDCSecret.
		case field.Kind() == reflect.Slice:
			// The JSON decoder writes into the backing array it finds.
			field.Set(reflect.AppendSlice(reflect.MakeSlice(field.Type(), 0, value.Len()), value))
		default:
			field.Set(value)
		}
		settings = append(settings, envSetting{key: key, name: name, field: field, value: value})
	})
	return settings, invalid
}

// resolveInvalidEnv returns the variables of the wrong type whose setting is
// in the config file: the file wins, so they do no harm. For the others it
// returns an error. decode decodes the config file.
//
// To find out what is in the file it decodes it once more, over a config that
// differs from the loaded one in these settings: a setting that keeps its
// value is not in the file. Only numbers, durations and booleans can be of the
// wrong type.
func resolveInvalidEnv(invalid []envSetting, decode func(*Config) error) (overridden []envSetting, err error) {
	if len(invalid) == 0 {
		return nil, nil
	}
	loaded := make(map[string]reflect.Value)
	for _, s := range invalid {
		loaded[s.key] = s.field
	}
	var probe Config
	probed, seeds := make(map[string]reflect.Value), make(map[string]any)
	walkEnvFields(reflect.ValueOf(&probe).Elem(), "", func(key string, field reflect.Value) {
		value, ok := loaded[key]
		if !ok {
			return
		}
		if value.IsZero() {
			setToOne(field)
		}
		probed[key], seeds[key] = field, field.Interface()
	})
	if err := decode(&probe); err != nil {
		return nil, err
	}
	var errs []error
	for _, s := range invalid {
		if probed[s.key].Interface() != seeds[s.key] {
			overridden = append(overridden, s)
		} else {
			errs = append(errs, fmt.Errorf("%s: %w", s.name, s.err))
		}
	}
	return overridden, errors.Join(errs...)
}

// setToOne stores 1 or true in a number, duration or boolean.
func setToOne(field reflect.Value) {
	switch {
	case field.CanInt():
		field.SetInt(1)
	case field.CanFloat():
		field.SetFloat(1)
	case field.Kind() == reflect.Bool:
		field.SetBool(true)
	}
}

// emptyListWins holds the lists whose explicit [] in the config file is a
// choice of its own: no trusted proxies means that no client may name its own
// address, which a variable must not undo.
var emptyListWins = map[string]bool{"api.trusted_proxies": true}

// resolveEnv runs after the config file has been decoded over the settings
// applyEnv stored. The file wins, except that an empty string or list in it
// counts as not set: an example's `password: ""` must not cancel
// SCANORAMA_DB_PASSWORD. The lists in emptyListWins are not excepted; a key
// without a value (null) counts as not set for them too. It returns the
// settings the file overrides.
func resolveEnv(settings []envSetting) []envSetting {
	var overridden []envSetting
	for _, s := range settings {
		k := s.field.Kind()
		explicitlyEmpty := k == reflect.Slice && !s.field.IsNil() && emptyListWins[s.key]
		if (k == reflect.String || k == reflect.Slice) && s.field.Len() == 0 && !explicitlyEmpty {
			s.field.Set(s.value)
			continue
		}
		if !reflect.DeepEqual(s.field.Interface(), s.value.Interface()) {
			overridden = append(overridden, s)
		}
	}
	return overridden
}

// dbPasswordFileEnv names a file that holds the database password, for a
// secret that should not sit in the environment or the config file.
const dbPasswordFileEnv = "SCANORAMA_DB_PASSWORD_FILE"

// addDBPasswordFile reads the file named by dbPasswordFileEnv and adds its
// content to settings as the value for database.password, so that resolveEnv
// gives it the same precedence as SCANORAMA_DB_PASSWORD. Trailing whitespace
// is not part of the password. Both variables together are an error, as are a
// file that cannot be read and an empty one. No error quotes the password.
func addDBPasswordFile(cfg *Config, settings []envSetting) ([]envSetting, error) {
	path := os.Getenv(dbPasswordFileEnv)
	if path == "" {
		return settings, nil
	}
	const key = "database.password"
	if os.Getenv(envName(key)) != "" {
		return nil, fmt.Errorf("%s and %s are both set, use only one", envName(key), dbPasswordFileEnv)
	}
	data, err := os.ReadFile(path) //nolint:gosec // the operator chooses the path
	if err != nil {
		message := "cannot read file"
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			message += ": " + pathErr.Err.Error()
		}
		return nil, fmt.Errorf("%s: %w", dbPasswordFileEnv, &configError{message, err})
	}
	password := strings.TrimRightFunc(string(data), unicode.IsSpace)
	if password == "" {
		return nil, fmt.Errorf("%s: file is empty", dbPasswordFileEnv)
	}
	return append(settings, envSetting{
		key:   key,
		name:  dbPasswordFileEnv,
		field: reflect.ValueOf(&cfg.Database.Password).Elem(),
		value: reflect.ValueOf(password),
	}), nil
}

// The two ways to give the OIDC client secret. A config may use only one.
const (
	oidcSecretKey     = "api.oidc.client_secret"
	oidcSecretFileKey = "api.oidc.client_secret_file"
)

// oidcSecretSources maps each of them to the other.
var oidcSecretSources = map[string]string{
	oidcSecretKey:     oidcSecretFileKey,
	oidcSecretFileKey: oidcSecretKey,
}

// resolveOIDCSecret runs after the config file has been decoded and before
// resolveEnv. applyEnv leaves the two settings alone, so they hold what the
// file says. When the file gives the secret either way, no variable for it
// counts: the variables are left out of the returned settings, and the ones
// that say something else are returned as overridden, under the key that is in
// the file. Otherwise resolveEnv stores the variables. Both ways in the file,
// or both in variables, stay for validation to reject.
func resolveOIDCSecret(o *OIDCConfig, settings []envSetting) (rest, overridden []envSetting) {
	inFile := map[string]string{oidcSecretKey: o.ClientSecret, oidcSecretFileKey: o.ClientSecretFile}
	if o.ClientSecret == "" && o.ClientSecretFile == "" {
		return settings, nil
	}
	for _, s := range settings {
		other := oidcSecretSources[s.key]
		switch {
		case other == "":
			rest = append(rest, s)
		case inFile[s.key] == "":
			s.key = other
			overridden = append(overridden, s)
		case inFile[s.key] != s.value.String():
			overridden = append(overridden, s)
		}
	}
	return rest, overridden
}

// mergeEnv settles the environment against the config file at path, which has
// been decoded into cfg: settings and invalid are what applyEnv returned. It
// reads SCANORAMA_DB_PASSWORD_FILE and warns about the variables the file
// overrides.
func mergeEnv(path string, cfg *Config, settings, invalid []envSetting, decode func(*Config) error) error {
	overridden, err := resolveInvalidEnv(invalid, decode)
	if err != nil {
		return err
	}
	settings, err = addDBPasswordFile(cfg, settings)
	if err != nil {
		return err
	}
	settings, secretOverridden := resolveOIDCSecret(&cfg.API.OIDC, settings)
	overridden = append(overridden, secretOverridden...)
	warnEnvOverridden(path, append(overridden, resolveEnv(settings)...))
	return recordSignInEnv(cfg, settings, decode)
}

// Probe the file on its own to distinguish a matching file value from a
// variable that supplies the setting. For booleans, start with the opposite
// value: explicit true and false both take precedence over the environment.
func recordSignInEnv(cfg *Config, settings []envSetting, decode func(*Config) error) error {
	signIn := make(map[string]envSetting)
	for _, s := range settings {
		if s.key == "api.auth_enabled" || strings.HasPrefix(s.key, "api.oidc.") {
			signIn[s.key] = s
		}
	}
	if len(signIn) == 0 {
		return nil
	}
	var file Config
	file.API.AuthEnabled = !cfg.API.AuthEnabled
	file.API.OIDC.Enabled = !cfg.API.OIDC.Enabled
	if err := decode(&file); err != nil {
		return err
	}
	walkEnvFields(reflect.ValueOf(&file.API).Elem(), "api.", func(key string, field reflect.Value) {
		s, ok := signIn[key]
		if !ok || !reflect.DeepEqual(s.field.Interface(), s.value.Interface()) {
			return
		}
		if isUnsetSignInField(field, s.value) {
			cfg.API.signInEnv = append(cfg.API.signInEnv, s.name)
		}
	})
	return nil
}

func isUnsetSignInField(file, env reflect.Value) bool {
	switch file.Kind() {
	case reflect.Bool:
		return file.Bool() != env.Bool()
	case reflect.String, reflect.Slice:
		return file.Len() == 0
	default:
		return false
	}
}

// warnedEnvOverrides records the variables already reported per config file and key:
// the CLI loads the same file more than once per command.
var warnedEnvOverrides sync.Map

// warnEnvOverridden logs each variable that has no effect because the file at
// path sets the same setting. It names the variable only: a value can be a
// secret.
func warnEnvOverridden(path string, overridden []envSetting) {
	for _, s := range overridden {
		if _, seen := warnedEnvOverrides.LoadOrStore(path+":"+s.name+":"+s.key, struct{}{}); seen {
			continue
		}
		slog.Warn("Environment variable has no effect: the config file sets another value; "+
			"remove the key from the file to use the variable",
			"variable", s.name, "key", s.key, "file", path)
	}
}

// walkEnvFields calls visit with the dotted YAML key of every setting in v
// that fits in an environment variable. Lists of structs and maps do not.
func walkEnvFields(v reflect.Value, prefix string, visit func(key string, field reflect.Value)) {
	t := v.Type()
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ",")
		if name == "-" {
			continue
		}
		key, field := prefix+name, v.Field(i)
		switch field.Kind() {
		case reflect.Struct:
			walkEnvFields(field, key+".", visit)
		case reflect.Map:
		case reflect.Slice:
			if field.Type().Elem().Kind() == reflect.String {
				visit(key, field)
			}
		default:
			visit(key, field)
		}
	}
}

var durationType = reflect.TypeFor[time.Duration]()

// parseEnvValue converts raw to a setting of type t. A list is separated by
// commas.
func parseEnvValue(raw string, t reflect.Type) (reflect.Value, error) {
	value := reflect.New(t).Elem()
	if t == durationType {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return value, errors.New("invalid duration, want a value such as 30s or 5m")
		}
		value.SetInt(int64(d))
		return value, nil
	}
	switch t.Kind() {
	case reflect.String:
		value.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return value, errors.New("invalid value, want true or false")
		}
		value.SetBool(b)
	case reflect.Int, reflect.Int64:
		n, err := strconv.ParseInt(raw, 10, t.Bits())
		if err != nil {
			return value, errors.New("invalid integer")
		}
		value.SetInt(n)
	case reflect.Float64:
		f, err := strconv.ParseFloat(raw, t.Bits())
		if err != nil {
			return value, errors.New("invalid number")
		}
		value.SetFloat(f)
	case reflect.Slice:
		items := make([]string, 0)
		for item := range strings.SplitSeq(raw, ",") {
			if item = strings.TrimSpace(item); item != "" {
				items = append(items, item)
			}
		}
		value.Set(reflect.ValueOf(items))
	default:
		return value, fmt.Errorf("cannot be set through the environment (%s)", t)
	}
	return value, nil
}
