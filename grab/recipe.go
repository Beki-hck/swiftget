package grab

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Site recipes: the choices made when grabbing from a site (what to take,
// in which formats, where to), remembered for the next page of that site.

// Recipe is what to take from pages of one site.
type Recipe struct {
	Host         string    `json:"host"`
	Kinds        []string  `json:"kinds"`        // ticked kinds: "image", "video", "document", "file", "link"
	SameSite     bool      `json:"sameSite"`     // only files from this site
	HideSmall    bool      `json:"hideSmall"`    // leave out icons and small pictures
	Text         bool      `json:"text"`         // save the page text
	Formats      []string  `json:"formats"`      // "docx", "pdf", "md"
	Tables       bool      `json:"tables"`       // save the tables
	TableFormats []string  `json:"tableFormats"` // "xlsx", "csv"
	Offline      bool      `json:"offline"`
	Folder       string    `json:"folder"` // "" = the usual Grabbed folder
	Used         time.Time `json:"used"`
}

// Recipes keeps them in <dir>\recipes.json.
type Recipes struct {
	path string
	mu   sync.Mutex
	m    map[string]Recipe
}

// RecipeHost is the name a recipe is kept under (no "www.", small letters).
func RecipeHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	return strings.TrimPrefix(h, "www.")
}

// OpenRecipes opens (or starts) the recipes kept in dir.
func OpenRecipes(dir string) (*Recipes, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	r := &Recipes{path: filepath.Join(dir, "recipes.json"), m: map[string]Recipe{}}
	if b, err := os.ReadFile(r.path); err == nil {
		_ = json.Unmarshal(b, &r.m)
	}
	return r, nil
}

func (r *Recipes) saveLocked() error {
	b, err := json.MarshalIndent(r.m, "", " ")
	if err != nil {
		return err
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, r.path)
}

var recipeKinds = map[string]bool{"image": true, "video": true, "document": true, "file": true, "link": true}
var textFormats = map[string]bool{"docx": true, "pdf": true, "md": true}
var tableFormats = map[string]bool{"xlsx": true, "csv": true}

func only(in []string, ok map[string]bool) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, x := range in {
		if ok[x] && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// Set remembers a recipe for its site.
func (r *Recipes) Set(x Recipe) (Recipe, error) {
	x.Host = RecipeHost(x.Host)
	if x.Host == "" {
		return Recipe{}, errors.New("This page has no site name to remember the choices for.")
	}
	x.Kinds = only(x.Kinds, recipeKinds)
	x.Formats = only(x.Formats, textFormats)
	x.TableFormats = only(x.TableFormats, tableFormats)
	x.Folder = strings.TrimSpace(x.Folder)
	if x.Folder != "" && !filepath.IsAbs(x.Folder) {
		return Recipe{}, errors.New("Choose a full folder path, like D:\\Downloads\\Grabbed.")
	}
	x.Used = time.Now()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.m[x.Host] = x
	return x, r.saveLocked()
}

// For gives the recipe for a site (ok = there is one).
func (r *Recipes) For(host string) (Recipe, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	x, ok := r.m[RecipeHost(host)]
	return x, ok
}

// Forget drops the recipe for a site.
func (r *Recipes) Forget(host string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m, RecipeHost(host))
	return r.saveLocked()
}

// List gives every recipe, by site name.
func (r *Recipes) List() []Recipe {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Recipe, 0, len(r.m))
	for _, x := range r.m {
		out = append(out, x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Host < out[j].Host })
	return out
}
