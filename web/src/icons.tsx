// Every icon of the interface. They all come from Lucide, one per meaning
// (design-system §5); nothing else draws an icon, and no font glyph stands
// in for one. The one exception is the CLIs' own marks, in agent-mark.tsx.

import {
  ArrowDown as LArrowDown,
  ArrowLeft as LArrowLeft,
  ArrowRight as LArrowRight,
  ArrowUp as LArrowUp,
  Bell as LBell,
  Check as LCheck,
  Copy as LCopy,
  CornerDownLeft as LCornerDownLeft,
  Cpu as LCpu,
  Clock as LClock,
  Gauge as LGauge,
  SquareCheck as LSquareCheck,
  SquarePen as LSquarePen,
  SquareTerminal as LSquareTerminal,
  ChevronDown as LChevronDown,
  ChevronLeft as LChevronLeft,
  ChevronRight as LChevronRight,
  ChevronUp as LChevronUp,
  Ellipsis as LEllipsis,
  Image as LImage,
  Laptop as LLaptop,
  CloudOff as LCloudOff,
  CircleDashed as LCircleDashed,
  LoaderCircle as LLoaderCircle,
  Maximize2 as LMaximize2,
  MemoryStick as LMemoryStick,
  MessageCircle as LMessageCircle,
  Minus as LMinus,
  Paperclip as LPaperclip,
  Pause as LPause,
  Pencil as LPencil,
  Plus as LPlus,
  Repeat as LRepeat,
  Search as LSearch,
  Settings as LSettings,
  Square as LSquare,
  X as LX,
  File as LFile,
  type LucideIcon,
  type LucideProps,
  WifiOff as LWifiOff,
  Video as LVideo,
  Music as LMusic,
  FileArchive as LFileArchive,
  FileText as LFileText,
  Play as LPlay,
  Share as LShare,
  Download as LDownload,
  Trash2 as LTrash2,
  HardDrive as LHardDrive,
  Zap as LZap,
  Terminal as LTerminal,
  GitFork as LGitFork,
  Keyboard as LKeyboard,
} from "lucide-react";

/** An icon as tall as the text around it and in that text's color, drawn
 * with 1.8 lines, hidden from screen readers: the button or the words
 * beside it carry the name. */
export function icon(Icon: LucideIcon, base = "ic", fixed?: LucideProps) {
  return function I({ className, ...props }: LucideProps) {
    return <Icon size="1em" strokeWidth={1.8} aria-hidden {...fixed} {...props} className={className ? `${base} ${className}` : base} />;
  };
}

export const FileIcon = icon(LFile);

/** Goes to another page or sheet. */
export const ChevronRight = icon(LChevronRight);
/** Back to the previous page, or up one folder. */
export const ChevronLeft = icon(LChevronLeft);
/** Opens in place, or the menu right under it. */
export const ChevronDown = icon(LChevronDown);
/** Closes what opened in place. */
export const ChevronUp = icon(LChevronUp);
/** More actions. */
export const Ellipsis = icon(LEllipsis);
/** Adds to the message, or to the end of a list. */
export const Plus = icon(LPlus);
export const Paperclip = icon(LPaperclip);
export const Pencil = icon(LPencil);
/** Sends. */
export const ArrowUp = icon(LArrowUp);
/** Interrupts the turn; the one filled icon. */
export const Square = icon(LSquare, "ic", { fill: "currentColor" });
/** Down to the newest message; the terminal's ↓ key. */
export const ArrowDown = icon(LArrowDown);
/** Copies a code block. */
export const Copy = icon(LCopy);
/** A task in a reply's list: still to do, and done. */
export const Box = icon(LSquare);
export const BoxChecked = icon(LSquareCheck);
export const SquarePen = icon(LSquarePen);
/** A push went out to you: the receipt in a conversation. */
export const Bell = icon(LBell);
/** Done; also the chosen one of several. */
export const Check = icon(LCheck);
/** Failed; also closes and clears. */
export const X = icon(LX);
/** In progress; turns unless the system asks for less motion. */
export const LoaderCircle = icon(LLoaderCircle, "ic spin");
/** Not over, and nothing here follows it: a command left in the background. */
export const CircleDashed = icon(LCircleDashed);
/** This device has no network; the server is out of reach. */
export const WifiOff = icon(LWifiOff);
export const CloudOff = icon(LCloudOff);
/** Canceled. */
export const Minus = icon(LMinus);
/** Filters a list. */
export const Search = icon(LSearch);
/** The sessions tab. */
export const MessageCircle = icon(LMessageCircle);
/** Settings: the gear on the home and the wide sidebar. */
export const Settings = icon(LSettings);
/** A photo or video to add to a message. */
export const ImageIcon = icon(LImage);
/** A computer. */
export const Laptop = icon(LLaptop);

/** Scheduled tasks. */
export const Clock = icon(LClock);
/** A scheduled task that runs more than once. */
export const Repeat = icon(LRepeat);

/** Agent-shared file types and menu actions. */
export const VideoIcon = icon(LVideo);
export const MusicIcon = icon(LMusic);
export const FileArchiveIcon = icon(LFileArchive);
export const FileTextIcon = icon(LFileText);
export const PlayIcon = icon(LPlay, "ic", { fill: "currentColor", stroke: "none" });
export const PlayMenuIcon = icon(LPlay);
export const PauseIcon = icon(LPause);
export function UnreadDotIcon() {
  return (
    <svg viewBox="0 0 24 24" className="ic" aria-hidden="true">
      <circle cx="12" cy="12" r="4" fill="currentColor" stroke="none" />
    </svg>
  );
}
export const ShareIcon = icon(LShare);
export const DownloadIcon = icon(LDownload);
export const TrashIcon = icon(LTrash2);

/** A computer's disk status. */
export const DiskIcon = icon(LHardDrive);
/** Direct connection marker. */
export const Zap = icon(LZap);
/** Terminal pane or open-in-terminal action. */
export const TerminalIcon = icon(LTerminal);
export const SquareTerminalIcon = icon(LSquareTerminal);
/** Terminal key strip & hardware status icons. */
export const ArrowLeft = icon(LArrowLeft);
export const ArrowRight = icon(LArrowRight);
export const CornerDownLeft = icon(LCornerDownLeft);
export const Maximize2 = icon(LMaximize2);
export const CpuIcon = icon(LCpu);
export const MemoryIcon = icon(LMemoryStick);
export const GaugeIcon = icon(LGauge);
/** Fork session action. */
export const GitForkIcon = icon(LGitFork);
/** Pure exclamation mark (no outer circle) centered inside 28px .ban-ic circles (~13px glyph height, 2.4 stroke). */
export function ExclamationMark(p: import("react").SVGProps<SVGSVGElement>) {
  const { className, ...rest } = p;
  return (
    <svg
      viewBox="0 0 16 16"
      fill="none"
      stroke="currentColor"
      strokeWidth={2.4}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={className ? `ic ${className}` : "ic"}
      {...rest}
    >
      <path d="M8 2.7v6.1" />
      <circle cx="8" cy="13.2" r="1.3" fill="currentColor" stroke="none" />
    </svg>
  );
}
/** Virtual keyboard toggle in the terminal key strip. */
export const KeyboardIcon = icon(LKeyboard);
