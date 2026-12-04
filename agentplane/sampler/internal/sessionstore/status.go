package sessionstore

import (
	"database/sql/driver"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
)

// scanStatus and statusValue are the text conversion shared by the stored lifecycle wrappers here.
// Scan leaves the receiver untouched when a column value is outside the parsed vocabulary.
func scanStatus[T ~string](src any, label string, parse func(string) (T, error)) (T, error) {
	var value string
	switch typed := src.(type) {
	case string:
		value = typed
	case []byte:
		value = string(typed)
	default:
		var absent T
		return absent, fmt.Errorf("%s status has type %T, expected string", label, src)
	}
	return parse(value)
}

func statusValue[T ~string](raw string, parse func(string) (T, error)) (driver.Value, error) {
	value, err := parse(raw)
	if err != nil {
		return nil, err
	}
	return string(value), nil
}

type processStatus executionstate.ProcessStatus

func (status *processStatus) Scan(src any) error {
	candidate, err := scanStatus(src, "process", executionstate.ParseProcessStatus)
	if err != nil {
		return err
	}
	*status = processStatus(candidate)
	return nil
}

func (status processStatus) Value() (driver.Value, error) {
	return statusValue(string(status), executionstate.ParseProcessStatus)
}

type cellStatus executionstate.CellStatus

func (status *cellStatus) Scan(src any) error {
	candidate, err := scanStatus(src, "cell", executionstate.ParseCellStatus)
	if err != nil {
		return err
	}
	*status = cellStatus(candidate)
	return nil
}

func (status cellStatus) Value() (driver.Value, error) {
	return statusValue(string(status), executionstate.ParseCellStatus)
}
