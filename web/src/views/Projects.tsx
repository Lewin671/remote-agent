import { t } from "../i18n";
// Everything that lists or manages projects (client-v34): one row and one
// list for the scope menu, the project picker and 项目管理.

import { useEffect, useRef, useState, type ReactNode } from "react";
import { useCoreHost, useProjectView, type Go } from "../core/host";
import { renderText } from "../core/text";
import { BannerAction, type BannerView, type ProjectListingView, type ProjectRowView } from "../gen/remoteagent/core/v1/home_view_pb";
import type { DirPickerView, HiddenProjectNoticeView, ManageProjectsView } from "../gen/remoteagent/core/v1/project_view_pb";
import type { Remote } from "../remote";
import { ActionSheet, Alert, Avatar, Banner, NavBar, PathText, Segmented, Sheet, StateMark } from "../ui";
import { Ellipsis, Laptop, LoaderCircle, Plus, Search, X } from "../icons";
import { DirBrowserView } from "./DirBrowser";

/** Core-driven banners shared by Home and ManageProjects. */
export function CoreBanners({ banners, onAction }: { banners: readonly BannerView[]; onAction: (action: BannerAction) => void }) {
  return (
    <>
      {banners.map((b) => {
        const kind = b.errorTone ? "err" : b.warnTone ? "warn" : undefined;
        const msg = renderText(b.text);
        if (!msg) return null;
        const act = renderText(b.actionLabel);
        const clickable = Boolean(act && b.action !== BannerAction.UNSPECIFIED);
        return (
          <Banner
            key={b.kind}
            kind={kind}
            clockIcon={b.clockIcon}
            onAction={clickable ? () => onAction(b.action) : undefined}
            action={clickable ? act : undefined}
          >
            {b.syncing && <><LoaderCircle />{" "}</>}
            {msg}
          </Banner>
        );
      })}
    </>
  );
}

/** One project row rendered directly from Core's ProjectRowView. */
export function ProjectItem({ p, onClick, end, onMore, onRetrySave, label }: { p: ProjectRowView; onClick: () => void; end?: ReactNode; onMore?: () => void; onRetrySave?: () => void; label?: string }) {
  const name = renderText(p.name) || t("projects.unknown");
  const sub = renderText(p.subtitle);
  const saveErr = renderText(p.saveError);
  const rowText = (
    <>
      <Avatar name={name} size="sm" />
      <div><b>{name}</b><small><PathText path={p.shortPath} />{sub ? ` · ${sub}` : ""}</small></div>
    </>
  );
  if (!onMore) {
    return <button className="pi" aria-label={label} onClick={onClick}>{rowText}{end}</button>;
  }
  return (
    <div className={"pi-wrap" + (p.syncing ? " busy" : "")}>
      <div className={"pi split" + (p.syncing ? " busy" : "")}>
        <button className="pm" onClick={onClick} aria-label={label}>{rowText}</button>
        <button className="dots" onClick={onMore} disabled={p.syncing} aria-label={t("projects.manage_named", { name })}>{p.syncing ? <LoaderCircle /> : <Ellipsis />}</button>
      </div>
      {saveErr && (
        <div className="pi-err" role="alert">
          <span>{saveErr}</span>
          {p.canRetrySave && onRetrySave && <button type="button" onClick={onRetrySave}>{t("common.retry")}</button>}
        </div>
      )}
    </div>
  );
}

/** The projects list rendered from Core's ProjectListingView. */
export function ProjectList({ listing, onSearch, item, onNew }: { listing: ProjectListingView; onSearch: (query: string) => void; item: (p: ProjectRowView) => ReactNode; onNew: () => void }) {
  const searchQueryRef = useRef(listing.searchQuery);
  const onSearchRef = useRef(onSearch);
  searchQueryRef.current = listing.searchQuery;
  onSearchRef.current = onSearch;
  useEffect(() => () => {
    if (searchQueryRef.current) onSearchRef.current("");
  }, []);
  return (
    <>
      {listing.canSearch && (
        <label className="find">
          <Search />
          <input aria-label={t("projects.search")} placeholder={t("projects.search")} value={listing.searchQuery} onChange={(e) => onSearch(e.target.value)} onKeyDown={(e) => e.key === "Escape" && onSearch("")} />
          {listing.searchQuery && <button className="x" aria-label={t("common.clear_search")} onClick={() => onSearch("")}><X /></button>}
        </label>
      )}
      <div className="plist">
        {listing.titled && <div className="fl">{t("projects.pinned")}</div>}
        {listing.pinned.length > 0 && <div className="grp">{listing.pinned.map(item)}</div>}
        {listing.titled && <div className="fl">{t("projects.others")}</div>}
        {listing.others.length > 0 && <div className="grp">{listing.others.map(item)}</div>}
        {listing.emptyMatch && <div className="hint">{renderText(listing.emptyMatch)}</div>}
        <div className="grp"><button className="pi add" onClick={onNew}><Plus /> {t("projects.new")}</button></div>
      </div>
    </>
  );
}

/** Core-driven directory picker sheet for adding a project. */
export function DirPickerSheet({ picker, fixedMachine, title, onNavigate, onConfirm, onBack, onClose }: { picker: DirPickerView; fixedMachine?: string; title?: string; onNavigate: (machineId: string, path: string) => void; onConfirm: (path: string) => void; onBack?: () => void; onClose: () => void }) {
  const [initialPath] = useState(() => `${picker.machineId}:${picker.currentPath}`);
  const dirty = picker.canConfirm && `${picker.machineId}:${picker.currentPath}` !== initialPath;
  const fixedEntry = fixedMachine ? picker.machines.find((x) => { return x.machineId === fixedMachine; }) : undefined;
  return (
    <Sheet onClose={onClose} dirty={dirty} title={title ?? t("projects.new_choose_directory")} back={onBack}>
      {fixedEntry ? (
        <div className="seg machines"><button type="button" className="on" disabled>{fixedEntry.name}</button></div>
      ) : !fixedMachine && picker.machines.length > 1 && (
        <Segmented className="full machines" label={t("common.machine")} value={picker.machineId || undefined} onChange={(id) => onNavigate(id, "")} options={picker.machines.map((x) => ({ value: x.machineId, disabled: !x.online, label: <><StateMark kind={x.online ? "online" : "off"} />{x.name}</> }))} />
      )}
      {!picker.showBrowser ? <div className="hint">{renderText(picker.statusNote)}</div> : (
        <DirBrowserView picker={picker} onOpenDir={(path) => onNavigate(picker.machineId, path)} onRetry={() => onNavigate(picker.machineId, picker.currentPath)} onConfirm={() => onConfirm(picker.currentPath)} />
      )}
    </Sheet>
  );
}

/** Pure ViewModel renderer for 项目管理; used by ManagePage and golden UI tests. */
export function ManageProjectsScreen(p: { vm: ManageProjectsView; onSearch: (query: string) => void; onTogglePin: (key: string) => void; onToggleHide: (key: string) => void; onOpenDirPicker: () => void; onDirNavigate: (machineId: string, path: string) => void; onCloseDirPicker: () => void; onAddProject: (path: string) => void; onSelectProject: (key: string) => void; onRetrySave?: (key?: string) => void; onRetryLoad?: () => void; onDismissChangedElsewhere?: () => void; onResetFilter?: () => void; onBack: () => void }) {
  const { vm } = p;
  const [menuKey, setMenuKey] = useState("");
  const [removingKey, setRemovingKey] = useState("");
  const allRows = vm.listing ? [...vm.listing.pinned, ...vm.listing.others] : [];
  const menu = menuKey ? allRows.find((r) => r.key === menuKey) : undefined;
  const removing = removingKey ? allRows.find((r) => r.key === removingKey) : undefined;
  const blocked = renderText(vm.blockedReason);
  const filterName = vm.filterMachineName || vm.filterMachineId;
  const onBannerAction = (action: BannerAction) => {
    if (action === BannerAction.RETRY_SAVE) p.onRetrySave?.("");
    else if (action === BannerAction.RETRY_LOAD) p.onRetryLoad?.();
    else if (action === BannerAction.DISMISS) p.onDismissChangedElsewhere?.();
  };
  return (
    <div className="page set">
      <NavBar onBack={p.onBack} title={t("projects.manage")} />
      <div className="body">
        <div className="manage">
          {vm.filterMachineId && (
            <div className="proj-filter-bar">
              <span className="proj-filter-pill">
                <Laptop />
                <span>{t("projects.filter_machine_subtitle", { name: filterName })}</span>
              </span>
              {p.onResetFilter && (
                <button type="button" className="link" onClick={p.onResetFilter}>
                  {t("projects.filter_show_all")}
                </button>
              )}
            </div>
          )}
          <CoreBanners banners={vm.banners} onAction={onBannerAction} />
          {vm.listing && (
            <ProjectList
              listing={vm.listing}
              onSearch={p.onSearch}
              onNew={p.onOpenDirPicker}
              item={(r) => (
                <ProjectItem
                  key={r.key}
                  p={r}
                  label={t("projects.view_sessions", { name: renderText(r.name) || t("projects.unknown") })}
                  onClick={() => p.onSelectProject(r.key)}
                  onMore={() => setMenuKey(r.key)}
                  onRetrySave={p.onRetrySave ? () => p.onRetrySave?.(r.key) : undefined}
                />
              )}
            />
          )}
          <div className="gf">{t("projects.remove_note")}</div>
        </div>
      </div>
      {menu && (
        <ActionSheet
          info={<><b>{renderText(menu.name)}</b><span className="mono"><PathText path={menu.shortPath} /></span></>}
          actions={[
            { label: menu.pinned ? t("projects.unpin") : t("projects.pin"), onClick: () => p.onTogglePin(menu.key), disabled: !vm.canEdit, note: blocked || undefined },
            { label: t("projects.remove_action"), red: true, onClick: () => setRemovingKey(menu.key), disabled: !vm.canEdit, group: 1 },
          ]}
          onClose={() => setMenuKey("")}
        />
      )}
      {removing && (
        <Alert
          title={t("projects.remove_title", { name: renderText(removing.name) || t("projects.unknown") })}
          text={t("projects.remove_explanation")}
          ok={t("common.remove")}
          danger
          onCancel={() => setRemovingKey("")}
          onOk={() => { setRemovingKey(""); p.onToggleHide(removing.key); }}
        />
      )}
      {vm.dirPicker?.open && <DirPickerSheet picker={vm.dirPicker} onNavigate={p.onDirNavigate} onConfirm={p.onAddProject} onClose={p.onCloseDirPicker} />}
    </div>
  );
}

const MANAGE_PICKER_KEY = "manage";

/** 项目管理: connected to CoreHost. */
export function ManagePage({ remote, machineId = "", go, onBack }: { remote: Remote; machineId?: string; go: Go; onBack: () => void }) {
  const host = useCoreHost(remote, go);
  const manage = useProjectView(host, "", true, machineId, MANAGE_PICKER_KEY).manage;
  if (!manage) return null;
  return (
    <ManageProjectsScreen
      vm={manage}
      onSearch={host.projectSetSearch}
      onTogglePin={host.projectTogglePin}
      onToggleHide={host.projectToggleHide}
      onOpenDirPicker={() => host.projectOpenDirPicker(false, "", "", MANAGE_PICKER_KEY)}
      onDirNavigate={(mid, path) => host.projectDirNavigate(mid, path, MANAGE_PICKER_KEY)}
      onCloseDirPicker={() => host.projectCloseDirPicker(MANAGE_PICKER_KEY)}
      onAddProject={(path) => host.projectAdd(path, MANAGE_PICKER_KEY)}
      onSelectProject={(scopeKey) => { host.homeSetScope(scopeKey); go(""); }}
      onRetrySave={host.projectRetrySave}
      onRetryLoad={host.homeRetryLoad}
      onDismissChangedElsewhere={host.dismissProjectChangedElsewhere}
      onResetFilter={machineId ? () => go("projects", true) : undefined}
      onBack={onBack}
    />
  );
}

/** On the page of a project that is off the list: one tap lists it again. */
export function RemovedNotice({ notice, onReadd }: { notice?: HiddenProjectNoticeView; onReadd: () => void }) {
  if (!notice?.active) return null;
  return (
    <>
      <Banner action={notice.busy ? t("projects.adding") : t("projects.add_again")} onAction={notice.actionEnabled && !notice.busy ? onReadd : undefined}>
        {renderText(notice.text) || t("projects.removed")}
      </Banner>
      {notice.error && <Banner kind="err">{renderText(notice.error)}</Banner>}
    </>
  );
}
