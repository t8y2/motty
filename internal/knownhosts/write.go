package knownhosts

type renameFile func(oldPath, newPath string) error

func (file *File) delete(match func(Entry) bool, wanted int, rename renameFile) error {
	if wanted == 0 {
		return nil
	}
	file.mu.Lock()
	defer file.mu.Unlock()

	original, err := file.read()
	if err != nil {
		return err
	}
	lines, _ := parseDocument(original)
	removed := 0
	for index := range lines {
		if lines[index].hasEntry && match(lines[index].entry) {
			lines[index].remove = true
			removed++
		}
	}
	if removed != wanted {
		return ErrNotFound
	}

	replacement := make([]byte, 0, len(original))
	for _, line := range lines {
		if !line.remove {
			replacement = append(replacement, original[line.start:line.end]...)
		}
	}
	return replaceKnownHosts(file.path, original, replacement, rename)
}
