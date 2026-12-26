import type { ReactNode } from "react";
import { getCoreHost, useScreenVersion, type CoreHost } from "../../core/host";
import { renderText } from "../../core/text";
import { ScreenTarget } from "../../gen/remoteagent/core/v1/app_pb";
import {
  SessionMenuItemKind,
  type HomeTileView,
  type HomeViewModel,
  type ScopeRowView,
  type SessionMenuItemView,
} from "../../gen/remoteagent/core/v1/home_view_pb";
import { SessionSimpleCommandKind } from "../../gen/remoteagent/core/v1/session_view_pb";
import { t } from "../../i18n";
import { Box, Check, ChevronRight, GitForkIcon, SquarePen, TerminalIcon, TrashIcon, X } from "../../icons";
import type { Remote } from "../../remote";
import { RenameDialog } from "../../sheets";
import { Alert, Avatar, Sheet } from "../../ui";
import { TilePopoverMenu, type TilePopoverMenuItem, type TilePopoverMenuRect } from "../TilePopoverMenu";
import { HomeTile } from "./HomeTile";

export interface ActiveSessionListMenu {
  sessionId: string;
  kind: "tile" | "row";
  rect: TilePopoverMenuRect;
}

export interface ResolvedSessionListMenu {
  sessionId: string;
  menuItems: readonly SessionMenuItemView[];
  tile?: HomeTileView;
  rect: TilePopoverMenuRect;
}

export function resolveSessionListMenu(
  vm: HomeViewModel,
  active: ActiveSessionListMenu | undefined,
): ResolvedSessionListMenu | undefined {
  if (!active) return undefined;
  if (active.kind === "tile") {
    const tile = vm.tiles.find((item) => item.sessionId === active.sessionId);
    if (!tile || tile.menuItems.length === 0) return undefined;
    return { sessionId: active.sessionId, menuItems: tile.menuItems, tile, rect: active.rect };
  }
  const att = vm.attention.find((r) => r.sessionId === active.sessionId);
  if (att) {
    if (att.menuItems.length === 0) return undefined;
    return { sessionId: active.sessionId, menuItems: att.menuItems, rect: active.rect };
  }
  const run = vm.running.find((r) => r.sessionId === active.sessionId);
  if (run && run.menuItems.length > 0) {
    return { sessionId: active.sessionId, menuItems: run.menuItems, rect: active.rect };
  }
  return undefined;
}

function listMenuItemIcon(kind: SessionMenuItemKind): ReactNode {
  switch (kind) {
    case SessionMenuItemKind.GO_TERMINAL:
      return <TerminalIcon />;
    case SessionMenuItemKind.RENAME:
      return <SquarePen />;
    case SessionMenuItemKind.FORK:
      return <GitForkIcon />;
    case SessionMenuItemKind.ABANDON_FORK:
      return <X />;
    case SessionMenuItemKind.INTERRUPT:
      return <Box />;
    case SessionMenuItemKind.END_SESSION:
      return <TrashIcon />;
    default:
      return null;
  }
}

export function ScopeMenuSheet({
  rows,
  anchor,
  onSelectScope,
  onManageProjects,
  onClose,
}: {
  rows: readonly ScopeRowView[];
  anchor?: { current: HTMLElement | null };
  onSelectScope: (scopeKey: string) => void;
  onManageProjects: () => void;
  onClose: () => void;
}) {
  const allRows = rows.filter((r) => r.allProjects);
  const projRows = rows.filter((r) => !r.allProjects);
  const renderScopeRow = (r: ScopeRowView) => {
    const name = renderText(r.name);
    const sub = renderText(r.subtitle);
    const line2 = r.allProjects ? sub : [r.shortPath, sub].filter(Boolean).join(" · ");
    return (
      <button key={r.allProjects ? "__all__" : r.key} type="button" className="pi" onClick={() => { onSelectScope(r.allProjects ? "" : r.key); onClose(); }}>
        <Avatar name={name} all={r.allProjects} />
        <div className="pn"><b>{name}</b>{line2 && <small className={r.allOffline ? "off" : undefined}>{line2}</small>}</div>
        {r.checked && <span className="ck"><Check /></span>}
      </button>
    );
  };
  const sheetTitle = t("home.choose_scope");
  const sheetClass = anchor ? "with-head" : undefined;
  const listClass = "plist";
  return (
    <Sheet onClose={onClose} anchor={anchor} className={sheetClass} title={sheetTitle}>
      <div className={listClass}>
        {Boolean(allRows.length) && <div className="grp">{allRows.map(renderScopeRow)}</div>}
        {Boolean(projRows.length) && <div className="grp">{projRows.map(renderScopeRow)}</div>}
        <div className="grp">
          <button type="button" className="pi act" onClick={() => { onClose(); onManageProjects(); }}>{t("projects.manage")}<ChevronRight className="chev" /></button>
        </div>
      </div>
    </Sheet>
  );
}

function TileMenuPopover({
  active,
  remote,
  onOpenTerminal,
  onRequestRename,
  onRequestEnd,
  onClose,
}: {
  active: ResolvedSessionListMenu;
  remote?: Remote;
  onOpenTerminal: (sessionId: string) => void;
  onRequestRename: (sessionId: string) => void;
  onRequestEnd: (sessionId: string) => void;
  onClose: () => void;
}) {
  const host = remote ? getCoreHost(remote) : undefined;

  const triggerItem = (item: SessionMenuItemView) => {
    if (!item.enabled || item.busy) return;
    if (!item.keepMenuOpen) onClose();
    switch (item.kind) {
      case SessionMenuItemKind.GO_TERMINAL:
        onOpenTerminal(active.sessionId);
        break;
      case SessionMenuItemKind.RENAME:
        onRequestRename(active.sessionId);
        break;
      case SessionMenuItemKind.FORK:
        host?.sessionSimpleCommand(active.sessionId, SessionSimpleCommandKind.FORK);
        break;
      case SessionMenuItemKind.ABANDON_FORK:
        if (item.slotKey) host?.sessionAbandonCommand(active.sessionId, item.slotKey);
        break;
      case SessionMenuItemKind.INTERRUPT:
        host?.sessionSimpleCommand(active.sessionId, SessionSimpleCommandKind.INTERRUPT);
        break;
      case SessionMenuItemKind.END_SESSION:
        onRequestEnd(active.sessionId);
        break;
    }
  };

  const menuItems: TilePopoverMenuItem[] = active.menuItems.map((item, idx) => ({
    key: `${item.kind}-${idx}`,
    group: item.group,
    label: renderText(item.label),
    note: renderText(item.noteText) || undefined,
    noteError: item.noteError,
    danger: item.danger,
    disabled: !item.enabled || item.busy,
    icon: listMenuItemIcon(item.kind),
    onClick: () => triggerItem(item),
  }));

  return (
    <TilePopoverMenu
      rect={active.rect}
      isTile={Boolean(active.tile)}
      liftSlot={active.tile ? <HomeTile tile={active.tile} lifted onOpen={onClose} onOpenMenu={() => undefined} /> : undefined}
      items={menuItems}
      onClose={onClose}
    />
  );
}

function SessionRenameModal({ host, sessionId, onClose }: { host: CoreHost; sessionId: string; onClose: () => void }) {
  useScreenVersion(host, ScreenTarget.SESSION);
  const vm = host.viewSession(sessionId);
  return (
    <RenameDialog
      header={vm.header}
      actions={vm.actions}
      onClose={onClose}
      onRename={(newTitle) => { host.sessionRename(sessionId, newTitle); }}
    />
  );
}

function SessionEndModal({ host, sessionId, onClose }: { host: CoreHost; sessionId: string; onClose: () => void }) {
  useScreenVersion(host, ScreenTarget.SESSION);
  const vm = host.viewSession(sessionId);
  return (
    <Alert
      title={t("session.end_title")}
      text={renderText(vm.actions?.endConfirmNote)}
      ok={t("session.end")}
      danger
      onCancel={onClose}
      onOk={() => {
        onClose();
        host.sessionSimpleCommand(sessionId, SessionSimpleCommandKind.STOP);
      }}
    />
  );
}

export function SessionListActionModals({
  activeMenu,
  renamingSid,
  endingSid,
  remote,
  onOpenTerminal,
  onRequestRename,
  onRequestEnd,
  onCloseMenu,
  onCloseRename,
  onCloseEnd,
}: {
  activeMenu?: ResolvedSessionListMenu;
  renamingSid: string;
  endingSid: string;
  remote?: Remote;
  onOpenTerminal: (sessionId: string) => void;
  onRequestRename: (sessionId: string) => void;
  onRequestEnd: (sessionId: string) => void;
  onCloseMenu: () => void;
  onCloseRename: () => void;
  onCloseEnd: () => void;
}) {
  const host = remote ? getCoreHost(remote) : undefined;
  return (
    <>
      {activeMenu && (
        <TileMenuPopover
          active={activeMenu}
          remote={remote}
          onOpenTerminal={onOpenTerminal}
          onRequestRename={onRequestRename}
          onRequestEnd={onRequestEnd}
          onClose={onCloseMenu}
        />
      )}
      {renamingSid && host && (
        <SessionRenameModal host={host} sessionId={renamingSid} onClose={onCloseRename} />
      )}
      {endingSid && host && (
        <SessionEndModal host={host} sessionId={endingSid} onClose={onCloseEnd} />
      )}
    </>
  );
}
