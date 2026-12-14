package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// CW20 exits: a listed wallet may execute a CW20 contract whose code
// checksum is configured as "cw20" only with one of the message shapes below.
// They move a balance to the recovery address or reduce an allowance the
// wallet granted earlier. The chain adapter checks the contract checksum. The
// message must be exactly one of
//
//	{"transfer":{"recipient":<recovery>,"amount":"<uint>"}}
//	{"decrease_allowance":{"spender":<address>,"amount":"<uint>"}}
//
// with no funds attached. Field names follow cw20-base. decrease_allowance
// must not carry the optional expires field (setting an expiry is not a
// removal of rights). <address> is any address the chain's address codec
// accepts; the recipient of a transfer must equal the canonical recovery
// address byte for byte. The JSON is parsed strictly: duplicate keys at any
// level, unknown or missing fields, other value types and trailing data are
// refused. Funds are checked by the chain adapter.

var uintRe = regexp.MustCompile(`^[0-9]{1,39}$`)

var (
	errContractMessage = errors.New("contract message")
	errNoAddrCheck     = errors.New("no address check configured")
	errTrailingData    = errors.New("trailing data after the JSON value")
	errTooDeep         = errors.New("JSON nested too deeply")
	errKeyNotString    = errors.New("object key is not a string")
	errDuplicateKey    = errors.New("duplicate JSON key")
	errUnexpectedDelim = errors.New("unexpected")
)

type fieldKind int

const (
	fieldRecovery fieldKind = iota + 1 // must equal the recovery address
	fieldAddr                          // any valid address
	fieldUint                          // decimal integer string
)

// cw20Exits lists the allowed execute messages and their exact fields.
var cw20Exits = map[string]map[string]fieldKind{
	"transfer":           {"recipient": fieldRecovery, "amount": fieldUint},
	"decrease_allowance": {"spender": fieldAddr, "amount": fieldUint},
}

// CheckCW20Exit checks a CW20 execute message against the allowed shapes.
// recovery is the canonical bech32 recovery address; validAddr reports
// whether a string is a valid account address for the chain.
func CheckCW20Exit(msg []byte, recovery string, validAddr func(string) error) error {
	v, err := StrictJSON(msg)
	if err != nil {
		return fmt.Errorf("contract message: %w", err)
	}
	top, ok := v.(map[string]any)
	if !ok || len(top) != 1 {
		return fmt.Errorf("%w must be an object with exactly one key", errContractMessage)
	}
	for _, k := range slices.Sorted(maps.Keys(top)) {
		x := top[k]
		fields, ok := cw20Exits[k]
		if !ok {
			return fmt.Errorf("%w %q is not allowed", errContractMessage, k)
		}
		body, ok := x.(map[string]any)
		if !ok {
			return fmt.Errorf("%w %q must hold an object", errContractMessage, k)
		}
		if len(body) != len(fields) {
			return fmt.Errorf("%w %q must have exactly the fields %s", errContractMessage, k, fieldNames(fields))
		}
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			kind := fields[name]
			raw, present := body[name]
			if !present {
				return fmt.Errorf("%w %q must have exactly the fields %s", errContractMessage, k, fieldNames(fields))
			}
			val, ok := raw.(string)
			if !ok || val == "" {
				return fmt.Errorf("%w %q field %s must be a non-empty string", errContractMessage, k, name)
			}
			switch kind {
			case fieldRecovery:
				if val != recovery {
					return fmt.Errorf("%w %q field %s must be the recovery address", errContractMessage, k, name)
				}
			case fieldAddr:
				if validAddr == nil {
					return errNoAddrCheck
				}
				if err := validAddr(val); err != nil {
					return fmt.Errorf("contract message %q field %s: %w", k, name, err)
				}
			case fieldUint:
				if !uintRe.MatchString(val) {
					return fmt.Errorf("%w %q field %s must be a decimal integer string", errContractMessage, k, name)
				}
			default:
				return fmt.Errorf("%w %q field %s has no check", errContractMessage, k, name)
			}
		}
	}
	return nil
}

// CW20ExitNames returns the names of the allowed CW20 exit messages, sorted.
func CW20ExitNames() []string { return slices.Sorted(maps.Keys(cw20Exits)) }

func fieldNames(f map[string]fieldKind) string {
	return strings.Join(slices.Sorted(maps.Keys(f)), " and ")
}

// StrictJSON decodes one JSON value and refuses duplicate object keys at any
// depth and any data after the value. Numbers are kept as json.Number.
func StrictJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	v, err := strictValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errTrailingData
	}
	return v, nil
}

const maxJSONDepth = 32

func strictValue(dec *json.Decoder, depth int) (any, error) {
	if depth > maxJSONDepth {
		return nil, errTooDeep
	}
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch d := t.(type) {
	case json.Delim:
		switch d {
		case '{':
			m := map[string]any{}
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, errKeyNotString
				}
				if _, dup := m[k]; dup {
					return nil, fmt.Errorf("%w %q", errDuplicateKey, k)
				}
				x, err := strictValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				m[k] = x
			}
			if _, err := dec.Token(); err != nil { // '}'
				return nil, err
			}
			return m, nil
		case '[':
			var a []any
			for dec.More() {
				x, err := strictValue(dec, depth+1)
				if err != nil {
					return nil, err
				}
				a = append(a, x)
			}
			if _, err := dec.Token(); err != nil { // ']'
				return nil, err
			}
			return a, nil
		}
		return nil, fmt.Errorf("%w %v", errUnexpectedDelim, d)
	default:
		return t, nil
	}
}
