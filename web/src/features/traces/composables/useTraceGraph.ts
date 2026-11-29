import { computed, type Ref } from "vue";
import type { Attributes } from "@/shared/api/otel";
import type { Span } from "@/shared/types/entities/span";
import { serviceColor } from "@/shared/utils/service-color";
import { diffMsPrecise } from "@/shared/utils/time";

import type {
  SpanNode,
  TraceDetail,
  TraceDiagnosis,
  TraceIssue,
} from "../types";

export interface ServiceLegendEntry {
  name: string;
  color: string;
}

const ERRNO_PATTERN =
  /\b(ENOENT|EACCES|EPERM|ECONNREFUSED|ECONNRESET|ETIMEDOUT|EPIPE|ENOTFOUND|EAI_AGAIN|EHOSTUNREACH|ENETUNREACH|EADDRINUSE|EEXIST|ENOSPC|EROFS|EISDIR|ENOTDIR|ELOOP|EMSGSIZE|EPROTO|EBADF)\b/;

function textAttr(attrs: Attributes, key: string): string | undefined {
  const value = attrs[key];
  return typeof value === "string" && value !== "" ? value : undefined;
}

function exceptionMessage(span: Span): string | undefined {
  const event = span.events.find(
    (entry) => entry.name.toLowerCase() === "exception",
  );
  if (event === undefined) return undefined;
  return textAttr(event.attributes, "exception.message");
}

function errorTypeName(span: Span): string | undefined {
  const direct = textAttr(span.attributes, "error.type");
  if (direct !== undefined) return direct;
  const event = span.events.find(
    (entry) => entry.name.toLowerCase() === "exception",
  );
  if (event === undefined) return undefined;
  return textAttr(event.attributes, "exception.type");
}

function capitalize(value: string): string {
  if (value === "") return value;
  return value.charAt(0).toUpperCase() + value.slice(1);
}

function cleanMessage(message: string): string {
  const first = (message.split("\n")[0] ?? "").trim();
  const matches = first.match(/'[^']+'|"[^"]+"|\/[^\s'"]{4,}/g);
  let out = first;
  if (matches !== null) {
    const counts = new Map<string, number>();
    for (const token of matches) {
      counts.set(token, (counts.get(token) ?? 0) + 1);
    }
    for (const [token, count] of counts) {
      if (count < 2) continue;
      const at = out.indexOf(token);
      if (at === -1) continue;
      const head = out.slice(0, at + token.length);
      const tail = out
        .slice(at + token.length)
        .split(token)
        .join("");
      out = `${head}${tail}`;
    }
    out = out
      .replace(/\s{2,}/g, " ")
      .replace(/,?\s*open\s*$/i, "")
      .trim();
  }
  const errno = ERRNO_PATTERN.exec(out);
  if (errno !== null && errno.index !== undefined) {
    const tail = out
      .slice(errno.index)
      .replace(/,?\s*open\s*['"]{2}\s*$/i, "")
      .trim();
    if (tail !== "") return tail;
  }
  return out;
}

function httpCodeLabel(span: Span): string | undefined {
  for (const key of ["http.response.status_code", "http.status_code"]) {
    const value = span.attributes[key];
    const code =
      typeof value === "number"
        ? value
        : typeof value === "string" && value !== ""
          ? Number(value)
          : NaN;
    if (Number.isFinite(code)) return `HTTP ${code}`;
  }
  return undefined;
}

function errorHeadline(span: Span): string {
  const raw =
    exceptionMessage(span) ??
    (span.statusMessage === "" ? undefined : span.statusMessage);
  if (raw !== undefined) {
    const cleaned = cleanMessage(raw);
    if (cleaned !== "") return capitalize(cleaned);
  }
  const errorType = errorTypeName(span);
  if (errorType !== undefined && errorType.trim() !== "") {
    return errorType.trim();
  }
  return httpCodeLabel(span) ?? "No error message recorded";
}

function hasSignal(span: Span): boolean {
  return (
    exceptionMessage(span) !== undefined ||
    span.statusMessage !== "" ||
    textAttr(span.attributes, "error.type") !== undefined
  );
}

function findOrigin(nodes: SpanNode[]): SpanNode | null {
  const flat: { node: SpanNode; depth: number }[] = [];
  const walk = (list: SpanNode[], depth: number): void => {
    for (const node of list) {
      flat.push({ node, depth });
      walk(node.children, depth + 1);
    }
  };
  walk(nodes, 0);
  const errors = flat.filter((entry) => entry.node.span.status === "error");
  if (errors.length === 0) return null;
  const errorIds = new Set(errors.map((entry) => entry.node.span.spanId));
  const byId = new Map(
    flat.map((entry) => [entry.node.span.spanId, entry.node]),
  );
  const hasErrorDescendant = new Set<string>();
  for (const entry of errors) {
    let parentId = entry.node.span.parentSpanId;
    while (parentId !== "") {
      if (errorIds.has(parentId)) hasErrorDescendant.add(parentId);
      const parent = byId.get(parentId);
      if (parent === undefined) break;
      parentId = parent.span.parentSpanId;
    }
  }
  const leaves = errors.filter(
    (entry) => !hasErrorDescendant.has(entry.node.span.spanId),
  );
  const informative = leaves.filter((entry) => hasSignal(entry.node.span));
  const pool = informative.length > 0 ? informative : leaves;
  let best = pool[0];
  if (best === undefined) return null;
  for (const entry of pool) {
    if (
      entry.depth > best.depth ||
      (entry.depth === best.depth &&
        entry.node.adjustedStartTime < best.node.adjustedStartTime)
    ) {
      best = entry;
    }
  }
  return best.node;
}

export function useTraceGraph(detail: Ref<TraceDetail | undefined>): {
  rootNodes: Ref<SpanNode[]>;
  rootSpan: Ref<Span | null>;
  spanCount: Ref<number>;
  timelineStartTime: Ref<string>;
  timelineDurationMs: Ref<number>;
  adjustedSpanCount: Ref<number>;
  serviceLegend: Ref<ServiceLegendEntry[]>;
  issues: Ref<TraceIssue[]>;
  diagnosis: Ref<TraceDiagnosis>;
  errorCount: Ref<number>;
  serviceCount: Ref<number>;
  spanStartMs: (node: SpanNode) => number;
  spanDurationMs: (node: SpanNode) => number;
  selfTimeMs: (spanId: string) => number;
  childCount: (spanId: string) => number;
  findNode: (spanId: string) => SpanNode | null;
  visibleSpans: (collapsed: Ref<Set<string>>) => Span[];
} {
  const nodes = computed((): SpanNode[] => detail.value?.spans ?? []);

  const flatNodes = computed((): SpanNode[] => {
    const out: SpanNode[] = [];
    const walk = (list: SpanNode[]): void => {
      for (const node of list) {
        out.push(node);
        walk(node.children);
      }
    };
    walk(nodes.value);
    return out;
  });

  const nodeById = computed((): Map<string, SpanNode> => {
    const map = new Map<string, SpanNode>();
    for (const node of flatNodes.value) map.set(node.span.spanId, node);
    return map;
  });

  const childDurations = computed((): Map<string, number> => {
    const map = new Map<string, number>();
    for (const node of flatNodes.value) {
      const span = node.span;
      if (span.parentSpanId === "") continue;
      const duration = diffMsPrecise(span.startTime, span.endTime);
      map.set(
        span.parentSpanId,
        (map.get(span.parentSpanId) ?? 0) +
          (Number.isNaN(duration) ? 0 : Math.max(duration, 0)),
      );
    }
    return map;
  });

  const childCounts = computed((): Map<string, number> => {
    const map = new Map<string, number>();
    for (const node of flatNodes.value) {
      const span = node.span;
      if (span.parentSpanId === "") continue;
      map.set(span.parentSpanId, (map.get(span.parentSpanId) ?? 0) + 1);
    }
    return map;
  });

  const rootNodes = nodes;

  const rootSpan = computed((): Span | null => {
    const firstRoot = nodes.value[0]?.span;
    if (firstRoot !== undefined) return firstRoot;
    return flatNodes.value[0]?.span ?? null;
  });

  const spanCount = computed((): number => flatNodes.value.length);

  const adjustedSpanCount = computed(
    (): number => flatNodes.value.filter((node) => node.shiftMs !== 0).length,
  );

  const timelineRange = computed((): { start: string; durationMs: number } => {
    const trace = detail.value?.trace;

    let start = "";
    let end = "";
    let startMs = Number.POSITIVE_INFINITY;
    let endMs = Number.NEGATIVE_INFINITY;

    for (const node of flatNodes.value) {
      const nodeStart = Date.parse(node.adjustedStartTime);
      if (Number.isFinite(nodeStart) && nodeStart < startMs) {
        start = node.adjustedStartTime;
        startMs = nodeStart;
      }

      const nodeEnd = Date.parse(node.adjustedEndTime);
      if (Number.isFinite(nodeEnd) && nodeEnd > endMs) {
        end = node.adjustedEndTime;
        endMs = nodeEnd;
      }
    }

    if ((start === "" || end === "") && trace !== undefined) {
      start = trace.startTime;
      end = trace.endTime;
    }

    if (start === "" || end === "") return { start: "", durationMs: 0 };

    const duration = diffMsPrecise(start, end);
    return {
      start,
      durationMs: Number.isNaN(duration) ? 0 : Math.max(duration, 0),
    };
  });

  const timelineStartTime = computed((): string => {
    return timelineRange.value.start;
  });

  const timelineDurationMs = computed((): number => {
    return timelineRange.value.durationMs;
  });

  const serviceLegend = computed((): ServiceLegendEntry[] => {
    const seen = new Set<string>();
    const legend: ServiceLegendEntry[] = [];
    for (const node of flatNodes.value) {
      const span = node.span;
      if (seen.has(span.service)) continue;
      seen.add(span.service);
      legend.push({ name: span.service, color: serviceColor(span.service) });
    }
    return legend;
  });

  const errorNodes = computed((): SpanNode[] =>
    flatNodes.value
      .filter((node) => node.span.status === "error")
      .sort((a, b) => {
        const durationA = diffMsPrecise(a.span.startTime, a.span.endTime);
        const durationB = diffMsPrecise(b.span.startTime, b.span.endTime);
        return (
          (Number.isNaN(durationB) ? 0 : durationB) -
          (Number.isNaN(durationA) ? 0 : durationA)
        );
      }),
  );

  const issues = computed((): TraceIssue[] =>
    errorNodes.value.map((node) => {
      const span = node.span;
      const duration = diffMsPrecise(span.startTime, span.endTime);
      return {
        spanId: span.spanId,
        name: span.name,
        service: span.service,
        durationMs: Number.isNaN(duration) ? 0 : Math.max(duration, 0),
        status: span.status,
      };
    }),
  );

  const diagnosis = computed((): TraceDiagnosis => {
    const origin = findOrigin(nodes.value);
    if (origin === null) {
      return {
        kind: "ok",
        spanId: null,
        spanName: "",
        service: "",
        headline: "",
        tail: "",
      };
    }
    const traceOk = detail.value?.trace.status === "ok";
    return {
      kind: "error",
      spanId: origin.span.spanId,
      spanName: origin.span.name,
      service: origin.span.service,
      headline: errorHeadline(origin.span),
      tail: traceOk ? " The request still completed with an ok status." : "",
    };
  });

  const errorCount = computed((): number => errorNodes.value.length);

  const serviceCount = computed((): number => serviceLegend.value.length);

  function spanStartMs(node: SpanNode): number {
    const start = timelineRange.value.start;
    if (start === "") return 0;
    const value = diffMsPrecise(start, node.adjustedStartTime);
    if (Number.isNaN(value)) return 0;
    return Math.max(value, 0);
  }

  function spanDurationMs(node: SpanNode): number {
    const value = diffMsPrecise(node.span.startTime, node.span.endTime);
    if (Number.isNaN(value)) return 0;
    return Math.max(value, 0);
  }

  function selfTimeMs(spanId: string): number {
    const node = nodeById.value.get(spanId);
    if (node === undefined) return 0;
    return Math.max(
      spanDurationMs(node) - (childDurations.value.get(spanId) ?? 0),
      0,
    );
  }

  function childCount(spanId: string): number {
    return childCounts.value.get(spanId) ?? 0;
  }

  function findNode(spanId: string): SpanNode | null {
    return nodeById.value.get(spanId) ?? null;
  }

  function visibleSpans(collapsed: Ref<Set<string>>): Span[] {
    const out: Span[] = [];
    const visit = (list: SpanNode[]): void => {
      for (const node of list) {
        out.push(node.span);
        if (!collapsed.value.has(node.span.spanId)) visit(node.children);
      }
    };
    visit(nodes.value);
    return out;
  }

  return {
    rootNodes,
    rootSpan,
    spanCount,
    timelineStartTime,
    timelineDurationMs,
    adjustedSpanCount,
    serviceLegend,
    issues,
    diagnosis,
    errorCount,
    serviceCount,
    spanStartMs,
    spanDurationMs,
    selfTimeMs,
    childCount,
    findNode,
    visibleSpans,
  };
}
