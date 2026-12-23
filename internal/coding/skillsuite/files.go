package skillsuite

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Files are what an answer makes of the files of a project, by their paths. A nil one is deleted.
type Files map[string]*File

// File is the whole new text of a file, or the changes in the text that it has. In JSON it is a text, one change, or a
// list of them.
type File struct {
	Text  string
	Edits []Edit

	// isBad is for one that is none of these. Parse says where it is, which UnmarshalJSON does not know.
	isBad bool
}

// Edit puts With in the place of Replace, which is in the file exactly once, so that nobody has to guess which one it is.
type Edit struct {
	Replace string `json:"replace"`
	With    string `json:"with"`
}

// UnmarshalJSON reads one of the three forms.
func (f *File) UnmarshalJSON(data []byte) error {
	*f = File{}
	f.isBad = f.read(data) != nil
	return nil
}

var errFile = errors.New("no form of a file")

func (f *File) read(data []byte) error {
	switch data[0] {
	case '"':
		return json.Unmarshal(data, &f.Text)
	case '{':
		data = append(append([]byte{'['}, data...), ']')
	case '[':
	default:
		return errFile
	}
	var edits []struct {
		Replace, With *string
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&edits); err != nil {
		return err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) || len(edits) == 0 {
		return errFile
	}
	for _, edit := range edits {
		if edit.Replace == nil || edit.With == nil || *edit.Replace == "" {
			return errFile
		}
		f.Edits = append(f.Edits, Edit{Replace: *edit.Replace, With: *edit.With})
	}
	return nil
}

// MarshalJSON writes what UnmarshalJSON reads.
func (f *File) MarshalJSON() ([]byte, error) {
	if len(f.Edits) > 0 {
		return json.Marshal(f.Edits)
	}
	return json.Marshal(f.Text)
}

// texts are the whole texts of the files after an answer. start reads one from before it. wrong says which change can't
// be done.
func (files Files) texts(start func(name string) (text string, isThere bool)) (texts map[string]*string, wrong []string) {
	texts = map[string]*string{}
	for name, file := range files {
		if file == nil {
			texts[name] = nil
			continue
		}
		text := file.Text
		if len(file.Edits) > 0 {
			isThere := false
			if text, isThere = start(name); !isThere {
				wrong = append(wrong, fmt.Sprintf("%s has a text to replace, but the project has no such file that can be read", name))
				continue
			}
		}
		for i, edit := range file.Edits {
			if n := strings.Count(text, edit.Replace); n != 1 {
				after := ""
				if i > 0 {
					after = " after the changes before it"
				}
				wrong = append(wrong, fmt.Sprintf("%s has the text to replace %d times%s, and it must be there once: %q", name, n, after, edit.Replace))
				break
			}
			text = strings.Replace(text, edit.Replace, edit.With, 1)
		}
		texts[name] = &text
	}
	return texts, wrong
}
