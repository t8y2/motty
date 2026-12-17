package workbench

import (
	"strings"
	"testing"

	"motty/internal/i18n"
)

func TestSFTPFilterMessagesCoverEveryError(t *testing.T) {
	kinds := []sftpFilterErrorKind{
		sftpFilterErrMissingValue, sftpFilterErrUnknownKind, sftpFilterErrUnknownType,
		sftpFilterErrBadExtension, sftpFilterErrBadSize, sftpFilterErrBadAge, sftpFilterErrBadDate, sftpFilterErrBadRange,
	}
	languages := []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese}
	states := make([]*State, len(languages))
	for index, language := range languages {
		states[index] = &State{messages: i18n.For(language)}
	}
	for _, kind := range kinds {
		err := &sftpFilterError{Kind: kind, Token: "size:>"}
		got := make([]string, len(states))
		for index, state := range states {
			got[index] = state.sftpFilterErrorMessage(err)
			if got[index] == "" || !strings.Contains(got[index], err.Token) {
				t.Fatalf("language %d error kind %d = %q, want non-empty containing %q", languages[index], kind, got[index], err.Token)
			}
		}
		if got[0] == got[1] || got[0] == got[2] || got[1] == got[2] {
			t.Fatalf("error kind %d translations are not distinct: en=%q zh=%q zh-TW=%q", kind, got[0], got[1], got[2])
		}
	}

	longToken := "size:>" + strings.Repeat("x", 60)
	display := states[0].sftpFilterErrorMessage(&sftpFilterError{Kind: sftpFilterErrBadSize, Token: longToken})
	if strings.Contains(display, longToken) || !strings.Contains(display, "…") || !strings.Contains(display, "size:>") {
		t.Fatalf("long token was not truncated for display: %q", display)
	}
	if states[0].sftpFilterErrorMessage(nil) != "" {
		t.Fatal("nil error should have no message")
	}
}

func TestSFTPFilterLocalizedControlLabelsExist(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		tools := i18n.For(language).Tools
		for name, value := range map[string]string{
			"Options": tools.FilesFilterOptions, "Title": tools.FilesFilterTitle, "Reset": tools.FilesFilterReset,
			"Kind": tools.FilesFilterKind, "Type": tools.FilesFilterType, "Extension": tools.FilesFilterExtension,
			"Size": tools.FilesFilterSize, "Modified": tools.FilesFilterModified,
			"KindFile": tools.FilesFilterKindFile, "KindFolder": tools.FilesFilterKindFolder, "KindLink": tools.FilesFilterKindLink,
			"Image": tools.FilesFilterTypeImage, "Document": tools.FilesFilterTypeDocument, "Spreadsheet": tools.FilesFilterTypeSpreadsheet,
			"Presentation": tools.FilesFilterTypePresentation, "Archive": tools.FilesFilterTypeArchive, "Audio": tools.FilesFilterTypeAudio,
			"Video": tools.FilesFilterTypeVideo, "Code": tools.FilesFilterTypeCode, "Other": tools.FilesFilterTypeOther,
			"Size100KB": tools.FilesFilterSizeUnder100KB, "Size1MB": tools.FilesFilterSizeUnder1MB, "SizeAt1MB": tools.FilesFilterSizeAtLeast1MB,
			"SizeAt100MB": tools.FilesFilterSizeAtLeast100MB, "SizeAt1GB": tools.FilesFilterSizeAtLeast1GB,
			"Age24h": tools.FilesFilterAge24Hours, "Age7d": tools.FilesFilterAge7Days, "Age30d": tools.FilesFilterAge30Days,
			"Today": tools.FilesFilterToday, "ExtPlaceholder": tools.FilesFilterExtPlaceholder, "CustomHint": tools.FilesFilterCustomHint,
			"TooLong": tools.FilesFilterTooLong, "ErrorFmt": tools.FilesFilterErrorFmt,
		} {
			if strings.TrimSpace(value) == "" {
				t.Errorf("language %d missing localized FilesFilter%s", language, name)
			}
		}
	}
}
