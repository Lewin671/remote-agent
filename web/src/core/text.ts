import { localeStore, t, type Locale, type MessageKey } from "../i18n";
import { TimestampStyle, type Text, type TimestampArg } from "../gen/remoteagent/core/v1/text_pb";

const timestampFormatters = new Map<string, Intl.DateTimeFormat>();

function getTimestampFormatter(loc: Locale, style: TimestampStyle): Intl.DateTimeFormat {
  const normalized = style === TimestampStyle.UNSPECIFIED ? TimestampStyle.DATE_TIME : style;
  const key = `${loc}:${normalized}`;
  let fmt = timestampFormatters.get(key);
  if (!fmt) {
    if (timestampFormatters.size >= 32) timestampFormatters.clear();
    switch (normalized) {
      case TimestampStyle.TIME:
        fmt = new Intl.DateTimeFormat(loc, { hour: "2-digit", minute: "2-digit", hour12: false });
        break;
      case TimestampStyle.WEEKDAY:
        fmt = new Intl.DateTimeFormat(loc, { weekday: "short" });
        break;
      case TimestampStyle.MONTH_DAY:
        fmt = new Intl.DateTimeFormat(loc, { month: "short", day: "numeric" });
        break;
      case TimestampStyle.MONTH_DAY_TIME:
        fmt = new Intl.DateTimeFormat(loc, {
          month: "short",
          day: "numeric",
          hour: "2-digit",
          minute: "2-digit",
          hour12: false,
        });
        break;
      case TimestampStyle.DATE:
        fmt = new Intl.DateTimeFormat(loc, { year: "numeric", month: "short", day: "numeric" });
        break;
      default:
        fmt = new Intl.DateTimeFormat(loc, {
          year: "numeric",
          month: "short",
          day: "numeric",
          hour: "2-digit",
          minute: "2-digit",
          hour12: false,
        });
        break;
    }
    timestampFormatters.set(key, fmt);
  }
  return fmt;
}

function formatTimestamp(ts?: TimestampArg, locale?: Locale): string {
  if (!ts) return "";
  const loc = locale ?? localeStore.snapshot();
  return getTimestampFormatter(loc, ts.style).format(new Date(Number(ts.unixMs)));
}

/** Renders a core Text protobuf message using the generated Web i18n runtime. */
export function renderText(txt?: Text, locale?: Locale): string {
  if (!txt) return "";
  if (txt.timestamp) return formatTimestamp(txt.timestamp, locale);
  if (txt.join.length > 0) {
    const parts = txt.join.map((part) => renderText(part, locale)).filter(Boolean);
    if (parts.length === 0) return "";
    const sep = txt.separatorKey
      ? t(txt.separatorKey as MessageKey, undefined as never, locale)
      : txt.separatorLiteral;
    return parts.join(sep);
  }
  if (txt.key) {
    const args: Record<string, string | number> = {};
    for (const a of txt.args) {
      switch (a.value.case) {
        case "strValue":
          args[a.name] = a.value.value;
          break;
        case "intValue":
          args[a.name] = Number(a.value.value);
          break;
        case "floatValue":
          args[a.name] = a.value.value;
          break;
        case "textValue":
          args[a.name] = renderText(a.value.value, locale);
          break;
        case "timestampValue":
          args[a.name] = formatTimestamp(a.value.value, locale);
          break;
      }
    }
    return t(txt.key as MessageKey, args as never, locale);
  }
  return txt.literal;
}
