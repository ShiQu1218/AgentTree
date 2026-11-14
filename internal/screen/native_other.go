//go:build !windows

package screen

// Desktop is a stub on non-Windows platforms where native desktop control is unavailable.
type Desktop struct{}

func NewDesktop() (*Desktop, error) {
	return nil, ErrUnavailable
}

func (*Desktop) Apply(in Input) error {
	if err := ValidateInput(in); err != nil {
		return err
	}
	return ErrUnavailable
}

func (*Desktop) Release() error {
	return ErrUnavailable
}

func (*Desktop) ReadClipboard() (string, error) {
	return "", ErrUnavailable
}

func (*Desktop) WriteClipboard(text string) error {
	if err := validateClipboardText(text); err != nil {
		return err
	}
	return ErrUnavailable
}

func (*Desktop) Close() error {
	return ErrUnavailable
}
