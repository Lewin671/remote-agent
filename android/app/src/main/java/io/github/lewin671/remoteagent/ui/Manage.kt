package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material3.Text
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.core.UiMessages
import io.github.lewin671.remoteagent.core.proto.BannerAction
import io.github.lewin671.remoteagent.core.proto.ManageProjectsView
import io.github.lewin671.remoteagent.core.proto.ProjectListingView
import io.github.lewin671.remoteagent.core.proto.ProjectRowView

/** One project row rendered directly from Core's [ProjectRowView]. */
@Composable
fun CoreProjectRow(
    pr: ProjectRowView,
    onClick: () -> Unit,
    clickLabel: String? = null,
    retryEnabled: Boolean = true,
    onRetry: (() -> Unit)? = null,
    end: @Composable () -> Unit,
) {
    val p = pal
    Row(Modifier.fillMaxWidth().heightIn(min = 52.dp), verticalAlignment = Alignment.CenterVertically) {
        Row(
            Modifier.weight(1f).heightIn(min = 52.dp).clickable(onClickLabel = clickLabel, onClick = onClick).padding(vertical = 6.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            val name = uiText(pr.name)
            ProjectAvatar(name, 34)
            Column(Modifier.weight(1f)) {
                Text(name, style = T.s17b, color = p.ink, maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(uiText(pr.subtitle), style = T.s13, color = p.ink2, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (pr.syncing) IconText(Lucide.LoaderCircle, uiText(UiMessages.projectsAndroidSyncing()), p.ink2, T.s12)
                if (pr.saveError.isCoreTextNotEmpty()) Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(uiText(pr.saveError), style = T.s12, color = p.red, modifier = Modifier.weight(1f, fill = false))
                    if (onRetry != null && pr.canRetrySave) {
                        Text(
                            " · " + uiText(UiMessages.commonRetry()),
                            style = T.s12b,
                            color = p.link,
                            modifier = Modifier.clickable(enabled = retryEnabled, onClick = onRetry),
                        )
                    }
                }
            }
        }
        end()
    }
}

/** The arrow of a project row that leads to the next step, where [ListItem] has it. The card leaves room at its end for 44 dp buttons. */
@Composable
fun ProjectRowArrow() = Box(Modifier.padding(start = 8.dp, end = 12.dp)) { Arrow(pal.ink3, T.s15) }

/**
 * The projects list driven by Core's [ProjectListingView]: pinned then others, search when
 * [ProjectListingView.canSearch] is true, empty match notice, and New Project.
 */
@Composable
fun CoreProjectList(
    listing: ProjectListingView,
    onSearch: (String) -> Unit,
    onNew: () -> Unit,
    card: Color = pal.groupSurface(),
    first: (@Composable () -> Unit)? = null,
    row: @Composable (ProjectRowView) -> Unit,
) {
    val p = pal
    var search by remember { mutableStateOf(listing.searchQuery) }
    val currentSearch by rememberUpdatedState(search)
    val currentQuery by rememberUpdatedState(listing.searchQuery)
    val currentOnSearch by rememberUpdatedState(onSearch)
    LaunchedEffect(listing.searchQuery) {
        if (listing.searchQuery.isEmpty() && search.isNotEmpty()) search = ""
    }
    DisposableEffect(Unit) {
        onDispose {
            if (currentSearch.isNotEmpty() || currentQuery.isNotEmpty()) {
                currentOnSearch("")
            }
        }
    }
    @Composable
    fun Card(rows: List<@Composable () -> Unit>) {
        val sheet = LocalOnSheet.current
        val shape = if (sheet) Radii.R22 else if (wideWindow()) Radii.R16 else Radii.R26
        Column(
            Modifier.fillMaxWidth().padding(bottom = 12.dp).clip(shape).background(card)
                .then(if (sheet) Modifier else Modifier.rim(p.dark, shape)).padding(start = 16.dp, end = 4.dp),
        ) {
            rows.forEachIndexed { i, r -> Box(if (i > 0) Modifier.topLine(p.hair, start = 46.dp, end = 12.dp) else Modifier) { r() } }
        }
    }
    // The card before a title has left 12 of the room over it.
    @Composable
    fun Title(text: String) = if (LocalOnSheet.current) Prose(text, Modifier.padding(top = 4.dp, bottom = 6.dp), T.s13b) else SectionLabel(text)

    if (listing.canSearch) FilterField(search, { search = it; onSearch(it) }, Modifier.padding(bottom = 12.dp), placeholder = uiText(UiMessages.projectsSearch()))
    if (!listing.searching && first != null) Card(listOf(first))
    if (listing.titled) Title(uiText(UiMessages.projectsPinned()))
    if (listing.pinnedCount > 0) Card(listing.pinnedList.map { pr -> @Composable { row(pr) } })
    if (listing.titled) Title(uiText(UiMessages.projectsOthers()))
    if (listing.othersCount > 0) Card(listing.othersList.map { pr -> @Composable { row(pr) } })
    if (listing.emptyMatch.isCoreTextNotEmpty()) Hint(uiText(listing.emptyMatch), Modifier.padding(bottom = 12.dp))
    Card(
        listOf {
            Row(
                Modifier.fillMaxWidth().heightIn(min = 52.dp).clickable(role = androidx.compose.ui.semantics.Role.Button, onClick = onNew),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                // As wide as the avatars, so that the words start where the names do.
                Box(Modifier.width(34.dp), contentAlignment = Alignment.Center) { Ic(Lucide.Plus, 20.dp, p.link) }
                Text(uiText(UiMessages.projectsNew()), style = T.s17b, color = p.link)
            }
        },
    )
}

/** Asks before a project leaves the list: there is no undo, only adding it again. */
@Composable
fun RemoveProjectConfirm(projectName: String, onDismiss: () -> Unit, onConfirm: () -> Unit) {
    Alert(
        uiText(UiMessages.projectsRemoveTitle(name = projectName)),
        uiText(UiMessages.projectsRemoveExplanation()),
        uiText(UiMessages.commonRemove()),
        danger = true,
        onDismiss = onDismiss,
    ) {
        onDismiss()
        onConfirm()
    }
}

private const val MANAGE_PICKER_KEY = "manage"

/** 项目管理: renders Core's [io.github.lewin671.remoteagent.core.proto.ManageProjectsView]. */
@Composable
fun ManageProjectsScreen(machineId: String = "") {
    val remote = LocalRemote.current
    val nav = LocalNav.current
    var activeMachineId by remember(machineId) { mutableStateOf(machineId) }
    val projectView = rememberCoreScreenView(
        remote.projectView,
        io.github.lewin671.remoteagent.core.proto.ProjectViewModel.getDefaultInstance(),
        remote,
        activeMachineId,
        matches = { it.hasManage() && it.manage.filterMachineId == activeMachineId },
    )
    val dirPicker by remember(remote) { remote.coreHost.watchDirPicker(MANAGE_PICKER_KEY) }
        .collectAsState(initial = projectView.manage.dirPicker)
    LaunchedEffect(activeMachineId) { remote.coreHost.openManageProjects(activeMachineId) }
    ManageProjectsScreenContent(
        manage = projectView.manage,
        dirPicker = dirPicker,
        onShowAllMachines = { activeMachineId = "" },
        onSearch = { remote.coreHost.setProjectSearch(it) },
        onSelectProject = { key -> remote.coreHost.setHomeScope(key); nav.home() },
        onOpenDirPicker = { remote.coreHost.openDirPicker(MANAGE_PICKER_KEY, forNewTask = false) },
        onCloseDirPicker = { remote.coreHost.closeDirPicker(MANAGE_PICKER_KEY) },
        onAddProject = { path -> remote.coreHost.addProject(path, MANAGE_PICKER_KEY) },
        onTogglePin = { key -> remote.coreHost.toggleProjectPin(key) },
        onToggleHide = { key -> remote.coreHost.toggleProjectHide(key) },
        onRetrySave = { key -> remote.coreHost.retryProjectSave(key) },
        onRetryLoad = { remote.coreHost.retryHomeLoad() },
        onDismissChangedElsewhere = { remote.coreHost.dismissProjectChangedElsewhere() },
    )
}

@Composable
internal fun ManageProjectsScreenContent(
    manage: ManageProjectsView,
    dirPicker: io.github.lewin671.remoteagent.core.proto.DirPickerView = manage.dirPicker,
    onShowAllMachines: () -> Unit = {},
    onSearch: (String) -> Unit = {},
    onSelectProject: (String) -> Unit = {},
    onOpenDirPicker: () -> Unit = {},
    onCloseDirPicker: () -> Unit = {},
    onAddProject: (String) -> Unit = {},
    onTogglePin: (String) -> Unit = {},
    onToggleHide: (String) -> Unit = {},
    onRetrySave: (String) -> Unit = {},
    onRetryLoad: () -> Unit = {},
    onDismissChangedElsewhere: () -> Unit = {},
) {
    var menu by remember { mutableStateOf<ProjectRowView?>(null) }
    var removing by remember { mutableStateOf<ProjectRowView?>(null) }
    var adding by remember { mutableStateOf(false) }
    val filterLabel = if (manage.filterMachineId.isNotEmpty()) {
        uiText(UiMessages.projectsFilterMachineSubtitle(manage.filterMachineName.ifEmpty { manage.filterMachineId }))
    } else null

    PageScaffold(uiText(UiMessages.projectsManage())) {
        // Read after PageScaffold's own GroupedSurface is installed, not before it, so the page's
        // own grey/white cards match the rest of a grouped page even called without that wrapper.
        val p = pal
        val listState = rememberLazyListState()
        LazyColumn(
            Modifier.weight(1f).scrollEdgeFades(listState).padding(horizontal = 16.dp).testTag("manage-projects-list"),
            listState,
            contentPadding = PaddingValues(top = 8.dp, bottom = 24.dp),
        ) {
            if (filterLabel != null) {
                item(key = "machine-filter") {
                    Notice(
                        filterLabel,
                        Modifier.padding(bottom = 12.dp),
                        action = uiText(UiMessages.projectsFilterShowAll()),
                        onAction = onShowAllMachines,
                    )
                }
            }
            if (manage.bannersCount > 0) {
                item(key = "banners") {
                    Column {
                        CoreBanners(manage.bannersList, Modifier.padding(bottom = 12.dp)) { action ->
                            when (action) {
                                BannerAction.BANNER_ACTION_RETRY_SAVE -> onRetrySave("")
                                BannerAction.BANNER_ACTION_RETRY_LOAD -> onRetryLoad()
                                BannerAction.BANNER_ACTION_DISMISS -> onDismissChangedElsewhere()
                                else -> Unit
                            }
                        }
                    }
                }
            }
            item(key = "list") {
                // The list keeps 16 from the screen for its cards, so words between them start 8 further in.
                CompositionLocalProvider(LocalHintInset provides 8.dp) {
                    Column {
                        CoreProjectList(
                            manage.listing,
                            onSearch = onSearch,
                            onNew = { onOpenDirPicker(); adding = true },
                            card = p.card,
                        ) { pr ->
                            CoreProjectRow(
                                pr,
                                onClick = { onSelectProject(pr.key) },
                                clickLabel = uiText(UiMessages.projectsAndroidViewHome()),
                                onRetry = { onRetrySave(pr.key) },
                            ) {
                                val name = uiText(pr.name)
                                Box(
                                    Modifier.size(44.dp).alpha(if (pr.syncing) 0.4f else 1f).clickable(enabled = !pr.syncing) { menu = pr },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    Ic(Lucide.Ellipsis, 20.dp, p.ink3, contentDescription = uiText(UiMessages.projectsManageNamed(name = name)))
                                }
                            }
                        }
                        GroupNote(uiText(UiMessages.projectsRemoveNote()))
                    }
                }
            }
        }
    }

    menu?.let { pr ->
        ActionSheet(
            info = { SheetInfo(uiText(pr.name), pr.shortPath) },
            groups = listOf(
                listOf(
                    SheetAction(
                        if (pr.pinned) uiText(UiMessages.projectsUnpin()) else uiText(UiMessages.projectsPin()),
                        enabled = manage.canEdit,
                        note = if (!manage.canEdit) uiText(manage.blockedReason) else "",
                    ) {
                        onTogglePin(pr.key)
                    },
                ),
                listOf(
                    SheetAction(uiText(UiMessages.projectsRemoveAction()), danger = true, enabled = manage.canEdit) {
                        removing = pr
                    },
                ),
            ),
            onDismiss = { menu = null },
        )
    }
    removing?.let { pr ->
        RemoveProjectConfirm(projectName = uiText(pr.name), onDismiss = { removing = null }) {
            onToggleHide(pr.key)
        }
    }
    if (adding) Sheet({ onCloseDirPicker(); adding = false }, scroll = false) {
        CoreDirPickerBody(
            dirPicker,
            onCancel = { onCloseDirPicker(); adding = false },
        ) { _, path ->
            onAddProject(path)
            adding = false
        }
    }
}
