package integrationpack

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"gorgeous-installer/internal/safepath"
)

type replacement struct {
	target, staged, backup string
	saved, swapped         bool
	createdParents         []string
}

func apply(project string, changes []change, action string) (result error) {
	pack := changes[len(changes)-1].p.manifest
	lock := filepath.Join(project, ".gorgeous-integration-transaction")
	keepBackups := false
	if action != "check" {
		if err := os.Mkdir(lock, 0700); err != nil {
			return fmt.Errorf("%s transaction unavailable: %w", pack.ID, err)
		}
		defer func() {
			if !keepBackups {
				result = errors.Join(result, os.RemoveAll(lock))
			}
		}()
	} else if _, err := os.Stat(lock); !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("a project integration transaction is active")
	}
	record, err := safepath.Inside(project, "Saved/GorgeousThings/IntegrationPacks/"+pack.ID+".json")
	if err != nil {
		return err
	}
	old, err := readReceipt(record)
	if err != nil {
		return err
	}
	var jobs []replacement
	next := receipt{}
	for i, c := range changes {
		rel, err := filepath.Rel(project, c.root)
		if err != nil {
			return err
		}
		if _, err = safepath.Inside(project, rel); err != nil {
			return err
		}
		for _, file := range c.p.files {
			if _, err := safepath.Inside(c.root, file); err != nil {
				return err
			}
		}
		match, err := inspect(c, old[c.p.manifest.ID], action, i < len(changes)-1)
		if err != nil {
			return fmt.Errorf("%s preflight: %w", c.p.manifest.ID, err)
		}
		if action == "check" {
			continue
		}
		if i == len(changes)-1 {
			next[pack.ID] = c.p.files
		}
		if match && !c.remove {
			continue
		}
		for _, dir := range c.p.manifest.PayloadPaths {
			dest, err := safepath.Inside(c.root, dir)
			if err != nil {
				return err
			}
			job := replacement{target: dest, backup: filepath.Join(lock, fmt.Sprintf("old-%d", len(jobs)))}
			if !c.remove {
				job.staged = filepath.Join(lock, fmt.Sprintf("new-%d", len(jobs)))
				if err = stage(c.p.source, dir, job.staged); err != nil {
					return fmt.Errorf("staging %s: %w", dir, err)
				}
			}
			jobs = append(jobs, job)
		}
	}
	if action == "check" {
		return nil
	}
	j := replacement{target: record, backup: filepath.Join(lock, "old-receipt")}
	if action != "remove" {
		data, err := json.Marshal(next)
		if err != nil {
			return err
		}
		j.staged = filepath.Join(lock, "new-receipt")
		if err = os.WriteFile(j.staged, data, 0644); err != nil {
			return err
		}
	}
	jobs = append(jobs, j)
	if err := commit(jobs); err != nil {
		if rollback := restore(jobs); rollback != nil {
			keepBackups = true
			return fmt.Errorf("%s: %w; rollback: %w (backups in %s)", pack.ID, err, rollback, lock)
		}
		return fmt.Errorf("%s commit rolled back: %w", pack.ID, err)
	}
	return nil
}

func restore(jobs []replacement) error {
	var err error
	for i := len(jobs) - 1; i >= 0; i-- {
		j := jobs[i]
		if j.swapped {
			err = errors.Join(err, os.Rename(j.target, j.staged))
		}
		if j.saved {
			err = errors.Join(err, os.Rename(j.backup, j.target))
		}
		for _, dir := range j.createdParents {
			if e := os.Remove(dir); e != nil && !errors.Is(e, fs.ErrNotExist) {
				err = errors.Join(err, e)
			}
		}
	}
	return err
}

func stage(source fs.FS, name, dest string) error {
	info, err := fs.Stat(source, name)
	if err != nil {
		return err
	}
	if info.Mode().IsRegular() {
		data, err := fs.ReadFile(source, name)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, data, 0644)
	}
	sub, err := fs.Sub(source, name)
	if err != nil {
		return err
	}
	return os.CopyFS(dest, sub)
}

func commit(jobs []replacement) error {
	for i := range jobs {
		j := &jobs[i]
		if _, err := os.Lstat(j.target); err == nil {
			if err = os.Rename(j.target, j.backup); err != nil {
				return err
			}
			j.saved = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if j.staged != "" {
			for dir := filepath.Dir(j.target); filepath.Dir(dir) != dir; dir = filepath.Dir(dir) {
				if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
					break
				}
				j.createdParents = append(j.createdParents, dir)
			}
			if err := os.MkdirAll(filepath.Dir(j.target), 0755); err != nil {
				return err
			}
			if err := os.Rename(j.staged, j.target); err != nil {
				return err
			}
			j.swapped = true
		}
	}
	return nil
}
