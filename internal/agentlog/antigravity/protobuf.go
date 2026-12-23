package antigravity

import "encoding/binary"

// field returns the fields of a protobuf message with this number: bytes for a text or a message, and a
// number for an integer. The databases of Antigravity have messages without a public description.
func field(message []byte, number uint64) (texts [][]byte, numbers []uint64, ok bool) {
	for len(message) > 0 {
		tag, n := binary.Uvarint(message)
		if n <= 0 {
			return nil, nil, false
		}
		message = message[n:]
		var size uint64
		switch tag & 7 {
		case 0:
			value, n := binary.Uvarint(message)
			if n <= 0 {
				return nil, nil, false
			}
			if tag>>3 == number {
				numbers = append(numbers, value)
			}
			size = uint64(n)
		case 1:
			size = 8
		case 2:
			length, n := binary.Uvarint(message)
			if n <= 0 || length > uint64(len(message)-n) {
				return nil, nil, false
			}
			message = message[n:]
			if tag>>3 == number {
				texts = append(texts, message[:length])
			}
			size = length
		case 5:
			size = 4
		default:
			return nil, nil, false
		}
		if size > uint64(len(message)) {
			return nil, nil, false
		}
		message = message[size:]
	}
	return texts, numbers, true
}

// inner returns the message in a field.
func inner(message []byte, number uint64) ([]byte, bool) {
	texts, _, ok := field(message, number)
	if !ok || len(texts) == 0 {
		return nil, false
	}
	return texts[len(texts)-1], true
}

// number returns the integer in a field.
func number(message []byte, of uint64) (int64, bool) {
	_, numbers, ok := field(message, of)
	if !ok || len(numbers) == 0 {
		return 0, false
	}
	const most = 1 << 40 // No answer has so many tokens: then the field means something else.
	last := numbers[len(numbers)-1]
	return int64(last), last < most //nolint:gosec // It is below most when it counts.
}
