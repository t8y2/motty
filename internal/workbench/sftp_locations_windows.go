package workbench

import "golang.org/x/sys/windows"

func nativeSFTPLocalPlaces() []sftpLocalPlace {
	return windowsSFTPLocalPlaces(windows.KnownFolderPath, localDriveLetters())
}

func windowsSFTPLocalPlaces(knownFolder func(*windows.KNOWNFOLDERID, uint32) (string, error), drives driveLetters) []sftpLocalPlace {
	ids := []*windows.KNOWNFOLDERID{windows.FOLDERID_Profile, windows.FOLDERID_Desktop, windows.FOLDERID_Downloads, windows.FOLDERID_Documents, windows.FOLDERID_Pictures, windows.FOLDERID_Music, windows.FOLDERID_Videos}
	var places []sftpLocalPlace
	for kind, id := range ids {
		// Honor relocated/OneDrive folders without verifying or creating them.
		if directory, err := knownFolder(id, windows.KF_FLAG_DONT_VERIFY); err == nil && directory != "" && validBookmarkLocal(directory) {
			places = append(places, sftpLocalPlace{kind: sftpLocalPlaceKind(kind), path: directory})
		}
	}
	for _, letter := range drives.letters() {
		places = append(places, sftpLocalPlace{kind: localPlaceDrive, path: string(letter) + `:\`})
	}
	return places
}
