package api

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ztmbuilds/tavrel/internal/jsonvalue"
	"github.com/ztmbuilds/tavrel/internal/store"
)

func adjustTrace(roots []*spanNode) {

	queue := slices.Clone(roots)

	for len(queue) > 0 {

		p := queue[0]
		queue = queue[1:]

		for _, c := range p.Children {

			if p.Domain != c.Domain {
				c.Shift, c.Note = calculateClockSkew(p, c)
			} else {
				c.Shift = p.Shift
			}

			c.AdjustedStartTime = c.Span.StartTime.Add(c.Shift)
			c.AdjustedEndTime = c.Span.EndTime.Add(c.Shift)
			c.AdjustedEvents = adjustEvents(c.Span.Events, c.Shift)

		}
		slices.SortFunc(p.Children, sortByAdjustedStartFunc)
		queue = append(queue, p.Children...)

	}
	slices.SortFunc(roots, sortByAdjustedStartFunc)

}

func sortByAdjustedStartFunc(a, b *spanNode) int {
	if c := a.AdjustedStartTime.Compare(b.AdjustedStartTime); c != 0 {
		return c
	}
	return strings.Compare(a.Span.SpanID, b.Span.SpanID)
}

func adjustEvents(events []store.Event, shift time.Duration) []store.Event {
	adjusted := make([]store.Event, len(events))
	for i, event := range events {
		adjusted[i] = event
		adjusted[i].Time = event.Time.Add(shift)
	}
	return adjusted
}

func clockDomain(resourceID int64, resourceAttributes jsonvalue.Attributes) string {

	if v, ok := resourceAttributes["host.id"].AsString(); ok {
		return "host.id=" + v
	}
	if v, ok := resourceAttributes["host.ip"].AsString(); ok {
		return "host.ip=" + v
	}

	if v, ok := resourceAttributes["host.name"].AsString(); ok {
		return "host.name=" + v
	}

	return fmt.Sprintf("resource=%d", resourceID)
}

func calculateClockSkew(p, c *spanNode) (time.Duration, string) {

	if !c.Span.StartTime.Before(p.AdjustedStartTime) && !c.Span.EndTime.After(p.AdjustedEndTime) {
		//child is within the parent. no evidence of skew
		return 0, ""
	}

	childDuration := c.Span.EndTime.Sub(c.Span.StartTime)
	parentDuration := p.AdjustedEndTime.Sub(p.AdjustedStartTime)

	if childDuration > parentDuration {
		// child span can't fit within the parent span so we just align their starts
		shift := p.AdjustedStartTime.Sub(c.Span.StartTime)
		return shift, fmt.Sprintf(
			"child (%s) is longer than parent (%s) and cannot fit; start aligned to parent (shifted %s)",
			childDuration, parentDuration, shift,
		)

	}

	/*
		targetStart is the time in the parent duration that the child doesn't account for.
		we can take it as network latency before the request arrives and after the response leaves.
		(parentDuration - childDuration) / 2 gives us an estimate of the network latency.
		applying it to the parent start time will allow us to estimate where the child
		 should actually start from within the parent span timeline
	*/
	targetStart := p.AdjustedStartTime.Add((parentDuration - childDuration) / 2)
	shift := targetStart.Sub(c.Span.StartTime)

	reason := "child ended after parent"
	if c.Span.StartTime.Before(p.AdjustedStartTime) {
		reason = "child started before parent"
	}
	return shift, fmt.Sprintf("%s; shifted %s to fit within parent", reason, shift)

}
