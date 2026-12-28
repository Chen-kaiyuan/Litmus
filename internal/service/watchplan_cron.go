package service

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cronSchedule struct {
	minutes, hours, dom, months, dow map[int]bool
	domAny, dowAny                   bool
	location                         *time.Location
}

func parseCron(expression, timezone string) (*cronSchedule, error) {
	parts := strings.Fields(expression)
	if len(parts) != 5 {
		return nil, fmt.Errorf("%w: cron 必须为 5 段", ErrInvalidArgument)
	}
	loc, err := time.LoadLocation(timezone)
	if err != nil {
		return nil, fmt.Errorf("%w: 无效时区", ErrInvalidArgument)
	}
	limits := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}}
	fields := make([]map[int]bool, 5)
	for i, part := range parts {
		fields[i], err = parseCronField(part, limits[i][0], limits[i][1], i == 4)
		if err != nil {
			return nil, fmt.Errorf("%w: cron 第 %d 段无效", ErrInvalidArgument, i+1)
		}
	}
	s := &cronSchedule{minutes: fields[0], hours: fields[1], dom: fields[2], months: fields[3], dow: fields[4], domAny: parts[2] == "*", dowAny: parts[4] == "*", location: loc}
	first := s.Next(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	second := s.Next(first)
	if first.IsZero() || second.IsZero() || second.Sub(first) < 5*time.Minute {
		return nil, fmt.Errorf("%w: cron 相邻触发至少间隔 5 分钟", ErrInvalidArgument)
	}
	return s, nil
}

func parseCronField(text string, min, max int, sunday bool) (map[int]bool, error) {
	result := map[int]bool{}
	for _, item := range strings.Split(text, ",") {
		step := 1
		base := item
		if pieces := strings.Split(item, "/"); len(pieces) == 2 {
			base = pieces[0]
			parsed, err := strconv.Atoi(pieces[1])
			if err != nil || parsed <= 0 {
				return nil, fmt.Errorf("step")
			}
			step = parsed
		} else if len(pieces) > 1 {
			return nil, fmt.Errorf("step")
		}
		start, end := min, max
		if base != "*" {
			bounds := strings.Split(base, "-")
			if len(bounds) > 2 {
				return nil, fmt.Errorf("range")
			}
			parsed, err := strconv.Atoi(bounds[0])
			if err != nil {
				return nil, err
			}
			start = parsed
			end = start
			if len(bounds) == 2 {
				parsed, err = strconv.Atoi(bounds[1])
				if err != nil {
					return nil, err
				}
				end = parsed
			}
		}
		if sunday && start == 7 {
			start = 0
			if end == 7 {
				end = 0
			}
		}
		if start < min || end > max || start > end {
			return nil, fmt.Errorf("bounds")
		}
		for value := start; value <= end; value += step {
			result[value] = true
		}
	}
	return result, nil
}

func (s *cronSchedule) Next(after time.Time) time.Time {
	candidate := after.In(s.location).Truncate(time.Minute).Add(time.Minute)
	for i := 0; i < 366*24*60*5; i++ {
		domMatch, dowMatch := s.dom[candidate.Day()], s.dow[int(candidate.Weekday())]
		dayMatch := (s.domAny && s.dowAny) || (s.domAny && dowMatch) || (s.dowAny && domMatch) || (!s.domAny && !s.dowAny && (domMatch || dowMatch))
		if s.minutes[candidate.Minute()] && s.hours[candidate.Hour()] && s.months[int(candidate.Month())] && dayMatch {
			return candidate
		}
		candidate = candidate.Add(time.Minute)
	}
	return time.Time{}
}
