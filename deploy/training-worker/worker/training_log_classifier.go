package main

import (
	"regexp"
	"strings"
)

var (
	ansiTrainingFormatting = regexp.MustCompile("\\x1b?\\[[0-9;]*[mK]")
	trainingError          = regexp.MustCompile(`(?i)(error|exception|traceback|failed|fatal|cuda|oom|out of memory|permission denied|errno|i/o error|cannot (open|read|write)|no such file or directory|killed|segfault|segmentation fault|aborted)`)
)

const (
	trainingClock = `(?:[0-9]+:)?[0-9]+:[0-9]{2}`
	trainingRate  = `(?:\?it/s|[0-9]+(?:\.[0-9]+)?(?:it/s|s/it))`
	trainingTime  = `(?: ?\[` + trainingClock + `(?:<(?:\?|` + trainingClock + `))?(?:, ?` + trainingRate + `)?\])?`
	barPattern    = `(?:100|[0-9]{1,2})%\|[ #=█▏▎▍▌▋▊▉-]+\| ?[0-9]+/[0-9]+` + trainingTime
	scanPrefix    = `(?:train|val): Scanning (?:<view>)?/[A-Za-z0-9_./-]+\.\.\.:? (?:[0-9]+ images, [0-9]+ backgrounds, [0-9]+ corrupt: )?`
	fontFamily    = `(?:DejaVu Sans(?: Mono)?|DejaVu Serif|Arial|Liberation (?:Sans|Serif|Mono)|Noto Sans(?: CJK (?:SC|JP))?|Noto Serif CJK SC)`
)

var (
	trainingSpace         = regexp.MustCompile(`[ \t\n]+`)
	trainingNumber        = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)
	bareTrainingBar       = regexp.MustCompile(`^` + barPattern)
	trainingBar           = regexp.MustCompile(`^(?:[0-9]+: ?)?` + barPattern)
	trainingScanBar       = regexp.MustCompile(`^` + scanPrefix + barPattern)
	validationHeader      = regexp.MustCompile(`^Class Images Instances Box\(P R mAP50 mAP50-95\)(?: (?:Mask|Pose)\(P R mAP50 mAP50-95\))?:?`)
	trainingTableHeader   = regexp.MustCompile(`^Epoch GPU_mem(?: [A-Za-z0-9_]+_loss)+ Instances Size(?: metrics/[A-Za-z0-9_/.()-]+)*`)
	trainingDivider       = regexp.MustCompile(`^[-=]{3,}`)
	trainingMetricLabel   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)
	trainingPath          = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
	matplotlibFontWarning = regexp.MustCompile(`^(?:/[A-Za-z0-9_./-]+\.py:[0-9]+: )?UserWarning: Glyph [0-9]+(?: \(\\N\{[A-Z0-9 -]+\}\))? missing from font\(s\) ` + fontFamily + `\.?$`)
	matplotlibFindFont    = regexp.MustCompile(`^findfont: Font family '` + fontFamily + `' not found\.$`)
	matplotlibSaveFrame   = regexp.MustCompile(`^(?:plt|fig)\.savefig\([A-Za-z_][A-Za-z0-9_]*, ?dpi=[0-9]+\)$`)
)

// Docker can preserve carriage returns or concatenate frames. Consume every
// fragment from the current offset so a later bar cannot hide a crash.
func isTrainingProgressLine(message string) bool {
	message = ansiTrainingFormatting.ReplaceAllString(message, "")
	seen := false
	for _, frame := range strings.Split(message, "\r") {
		frame = strings.Trim(trainingSpace.ReplaceAllString(frame, " "), " ")
		if frame == "" {
			continue
		}
		seen = true
		// This warning alone contains "failed", "Errno" and "Permission denied".
		if isMatplotlibCacheMkdirWarning(frame) {
			continue
		}
		if trainingDigits(frame) || trainingError.MatchString(frame) {
			return false
		}
		if !isBenignTrainingWarning(frame) && !isTrainingProgressFrame(frame) {
			return false
		}
	}
	return seen
}

func isTrainingProgressFrame(frame string) bool {
	for len(frame) > 0 {
		end := 0
		for _, pattern := range []*regexp.Regexp{trainingScanBar, validationHeader, trainingTableHeader, trainingDivider, trainingBar} {
			if match := pattern.FindStringIndex(frame); match != nil {
				end = match[1]
				break
			}
		}
		if end == 0 {
			end = parseEpochPrefix(frame)
		}
		if end == 0 {
			end = parseMetricRow(frame)
		}
		if end == 0 {
			return false
		}
		frame = strings.TrimPrefix(frame[end:], " ")
	}
	return true
}

func trainingToken(value string, position int) (string, int) {
	if position < len(value) && value[position] == ' ' {
		position++
	}
	token, _, _ := strings.Cut(value[position:], " ")
	return token, position + len(token)
}

func trainingDigits(value string) bool {
	if value == "" {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func trainingFraction(value string) bool {
	parts := strings.Split(value, "/")
	return len(parts) == 2 && trainingDigits(parts[0]) && trainingDigits(parts[1])
}

func trainingMemory(value string) bool {
	return strings.HasSuffix(value, "G") && trainingNumber.MatchString(strings.TrimSuffix(value, "G"))
}

// Detection, segmentation and pose use 3, 4 and 5 losses respectively.
// The final two integer fields are instances and size, followed by an
// optional bar or validation metrics.
func parseEpochPrefix(value string) int {
	epoch, end := trainingToken(value, 0)
	if !trainingFraction(epoch) {
		return 0
	}
	memory, end := trainingToken(value, end)
	if !trainingMemory(memory) {
		return 0
	}
	previousInteger := false
	var validColumns [8]bool
	count := 0
	for {
		token, next := trainingToken(value, end)
		number := strings.TrimSuffix(token, ":")
		if !trainingNumber.MatchString(number) {
			break
		}
		count++
		integer := trainingDigits(number)
		if count >= 5 && count <= 7 && previousInteger && integer {
			validColumns[count] = true
		}
		if token != number {
			if count > 7 || !validColumns[count] {
				return 0
			}
			if bar := bareTrainingBar.FindStringIndex(strings.TrimPrefix(value[next:], " ")); bar != nil {
				return next + 1 + bar[1]
			}
			return 0
		}
		previousInteger = integer
		end = next
	}
	for _, metrics := range []int{0, 4, 8} {
		if columns := count - metrics; columns >= 5 && columns <= 7 && validColumns[columns] {
			return end
		}
	}
	return 0
}

func parseMetricRow(value string) int {
	label, end := trainingToken(value, 0)
	if !trainingMetricLabel.MatchString(label) {
		return 0
	}
	images, end := trainingToken(value, end)
	instances, end := trainingToken(value, end)
	if !trainingDigits(images) || !trainingDigits(instances) {
		return 0
	}
	count := 0
	for {
		token, next := trainingToken(value, end)
		if !trainingNumber.MatchString(token) {
			break
		}
		count++
		end = next
	}
	if count != 4 && count != 8 {
		return 0
	}
	return end
}

func isBenignTrainingWarning(frame string) bool {
	return matplotlibFontWarning.MatchString(frame) || matplotlibFindFont.MatchString(frame) ||
		matplotlibSaveFrame.MatchString(frame) || isMatplotlibCacheFallback(frame)
}

func isMatplotlibCacheMkdirWarning(frame string) bool {
	prefix := "mkdir -p failed for path "
	marker := "/.config/matplotlib: [Errno 13] Permission denied: '"
	if !strings.HasPrefix(frame, prefix) {
		return false
	}
	rest := frame[len(prefix):]
	markerAt := strings.Index(rest, marker)
	if markerAt < 1 {
		return false
	}
	configPath := rest[:markerAt]
	if !trainingPath.MatchString(configPath) || trainingError.MatchString(configPath) {
		return false
	}
	return rest[markerAt+len(marker):] == configPath+"'"
}

func isMatplotlibCacheFallback(frame string) bool {
	prefix := "Matplotlib created a temporary cache directory at "
	middle := " because there was an issue with the default path ("
	suffix := "); it is highly recommended to set the MPLCONFIGDIR environment variable to a writable directory, in particular to speed up the import of Matplotlib and to better support multiprocessing."
	if !strings.HasPrefix(frame, prefix) || !strings.HasSuffix(frame, suffix) {
		return false
	}
	rest := strings.TrimSuffix(strings.TrimPrefix(frame, prefix), suffix)
	middleAt := strings.Index(rest, middle)
	if middleAt < 1 {
		return false
	}
	return trainingPath.MatchString(rest[:middleAt]) && trainingPath.MatchString(rest[middleAt+len(middle):])
}
