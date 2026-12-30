package mywant

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The person's own recipes — made through the API, saved from a want, or a
// plain file they put in ~/.mywant/recipes — are kept in resources.db
// (resource_db.go), one row each, its YAML as written. A custom's recipes
// stay links into its checkout, and the server's in the binary.
//
// A recipe is found by its path wherever recipes are read (a custom target
// type's RecipePath, the loader): a kept one's path is KeptRecipePath(key),
// which GenericRecipeLoader.ReadFile reads from its row.

// keptRecipePrefix begins the path of a kept recipe.
const keptRecipePrefix = "resources.db:recipes/"

// KeptRecipePath is the path a kept recipe is read by.
func KeptRecipePath(key string) string { return keptRecipePrefix + key }

// IsKeptRecipePath: a path that names a kept recipe.
func IsKeptRecipePath(path string) bool { return strings.HasPrefix(path, keptRecipePrefix) }

// KeptRecipeKey is a recipe's key, as its file was named: its custom type,
// else its name, spaces as dashes.
func KeptRecipeKey(customType, name string) string {
	key := customType
	if key == "" {
		key = name
	}
	return strings.ReplaceAll(key, " ", "-")
}

func keptRecipes() (*KeptTable, error) { return ResourceTable("recipes") }

// KeepRecipe keeps a recipe's YAML under key; the path it is read by.
func KeepRecipe(key string, data []byte) (string, error) {
	t, err := keptRecipes()
	if err == nil {
		err = t.Put(key, data)
	}
	return KeptRecipePath(key), err
}

// ForgetRecipe deletes the kept recipe of key.
func ForgetRecipe(key string) error {
	t, err := keptRecipes()
	if err != nil {
		return err
	}
	return t.Delete(key)
}

// KeptRecipeKeys are the kept recipes' keys, in order.
func KeptRecipeKeys() ([]string, error) {
	t, err := keptRecipes()
	if err != nil {
		return nil, err
	}
	var keys []string
	err = t.Each(func(id string, _ []byte) error { keys = append(keys, id); return nil })
	return keys, err
}

// readKeptRecipe is the YAML of the kept recipe at path.
func readKeptRecipe(path string) ([]byte, error) {
	t, err := keptRecipes()
	if err != nil {
		return nil, err
	}
	data, ok, err := t.Get(strings.TrimPrefix(path, keptRecipePrefix))
	if err == nil && !ok {
		err = os.ErrNotExist
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read recipe %s: %w", path, err)
	}
	return data, nil
}

// TakeInUserRecipes keeps each plain recipe file in dir (not a link: a
// custom's) as a row, and renames it .imported. How many.
func TakeInUserRecipes(dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	n := 0
	for _, e := range entries {
		ext := strings.ToLower(filepath.Ext(e.Name()))
		if !e.Type().IsRegular() || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return n, err
		}
		if _, err := KeepRecipe(strings.TrimSuffix(e.Name(), filepath.Ext(e.Name())), data); err != nil {
			return n, err
		}
		if err := os.Rename(path, path+".imported"); err != nil {
			return n, err
		}
		n++
	}
	if n > 0 {
		InfoLog("[RECIPE] took %d recipes from %s into resources.db (kept as .imported)", n, dir)
	}
	return n, nil
}

// Get is one row's bytes.
func (t *KeptTable) Get(id string) ([]byte, bool, error) {
	var data []byte
	err := t.db.QueryRow(`SELECT data FROM `+t.name+` WHERE id = ?`, id).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	return data, err == nil, err
}
