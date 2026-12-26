package io.github.lewin671.remoteagent

import android.content.Intent
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.animation.EnterTransition
import androidx.compose.animation.ExitTransition
import androidx.compose.animation.core.FiniteAnimationSpec
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.foundation.background
import io.github.lewin671.remoteagent.ui.Motion
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.material3.Surface
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalFocusManager
import androidx.navigation.NavBackStackEntry
import androidx.navigation.NavGraphBuilder
import androidx.navigation.NavHostController
import androidx.navigation.compose.NavHost
import androidx.navigation.compose.composable
import androidx.navigation.compose.currentBackStackEntryAsState
import androidx.navigation.compose.rememberNavController
import io.github.lewin671.remoteagent.core.Remote
import io.github.lewin671.remoteagent.data.Settings
import io.github.lewin671.remoteagent.push.Notifier
import io.github.lewin671.remoteagent.push.VisiblePushSession
import io.github.lewin671.remoteagent.ui.ApprovalPage
import io.github.lewin671.remoteagent.ui.appendDraftText
import io.github.lewin671.remoteagent.ui.forPage
import io.github.lewin671.remoteagent.ui.DeviceScreen
import io.github.lewin671.remoteagent.ui.LocalNav
import io.github.lewin671.remoteagent.ui.LocalRemote
import io.github.lewin671.remoteagent.ui.ManageProjectsScreen
import io.github.lewin671.remoteagent.ui.Nav
import io.github.lewin671.remoteagent.ui.NewProjectScreen
import io.github.lewin671.remoteagent.ui.OpenTerminal
import io.github.lewin671.remoteagent.ui.PairScreen
import io.github.lewin671.remoteagent.ui.PlanPage
import io.github.lewin671.remoteagent.ui.ProjectScreen
import io.github.lewin671.remoteagent.ui.RaTheme
import io.github.lewin671.remoteagent.ui.RecoveryScreen
import io.github.lewin671.remoteagent.ui.SessionScreen
import io.github.lewin671.remoteagent.ui.SettingsScreen
import io.github.lewin671.remoteagent.ui.pal
import kotlinx.coroutines.launch

class MainActivity : ComponentActivity() {
    /** A session to open, from a notification. */
    private val openSession = mutableStateOf<Pair<String, String?>?>(null)
    /** The device page, from a recovery notification. */
    private val openDevices = mutableStateOf(false)
    private val openScheduled = mutableStateOf(false)
    /** The computer whose 电脑状态 a disk notification opens. */
    private val openMachineStatus = mutableStateOf<String?>(null)

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        io.github.lewin671.remoteagent.ui.Motion.observe(applicationContext)
        val app = application as RaApp
        val initialTheme = app.prefs.cachedTheme()
        val initialPalette = app.prefs.cachedPalette()
        applySplashScreenPalette(this, initialPalette)
        val sysNight = (resources.configuration.uiMode and android.content.res.Configuration.UI_MODE_NIGHT_MASK) ==
            android.content.res.Configuration.UI_MODE_NIGHT_YES
        val initialDark = when (initialTheme) {
            io.github.lewin671.remoteagent.data.ThemeMode.SYSTEM -> sysNight
            io.github.lewin671.remoteagent.data.ThemeMode.LIGHT -> false
            io.github.lewin671.remoteagent.data.ThemeMode.DARK -> true
        }
        val initialTokens = io.github.lewin671.remoteagent.ui.PalettesGenerated.resolve(initialPalette, initialDark)
        window.setBackgroundDrawable(android.graphics.drawable.ColorDrawable(initialTokens.base.toArgb()))
        androidx.core.view.WindowCompat.getInsetsController(window, window.decorView).apply {
            isAppearanceLightStatusBars = !initialDark
            isAppearanceLightNavigationBars = !initialDark
        }
        enableEdgeToEdge()
        // With three buttons the system would lay its own pale band over the bottom of every page,
        // across the sidebar and the main pane alike; each page already fades its content out there.
        if (android.os.Build.VERSION.SDK_INT >= 29) window.isNavigationBarContrastEnforced = false
        else window.navigationBarColor = android.graphics.Color.TRANSPARENT
        openSession.value = target(intent)
        openMachineStatus.value = parseLaunchMachineStatus(intent)
        openDevices.value = intent?.getBooleanExtra(Notifier.EXTRA_SECURITY, false) == true
        setContent {
            val settings by app.prefs.settings.collectAsState(Settings(theme = initialTheme, palette = initialPalette))
            LaunchedEffect(settings.palette) {
                applySplashScreenPalette(this@MainActivity, settings.palette)
            }
            RaTheme(settings.theme, settings.palette) {
                val p = pal
                androidx.compose.runtime.SideEffect {
                    window.setBackgroundDrawable(android.graphics.drawable.ColorDrawable(p.base.toArgb()))
                    androidx.core.view.WindowCompat.getInsetsController(window, window.decorView).apply {
                        isAppearanceLightStatusBars = !p.dark
                        isAppearanceLightNavigationBars = !p.dark
                    }
                }
                Surface(Modifier.fillMaxSize(), color = p.base) {
                    val coreHost = remember(app) { app.ensureForegroundCoreHost() }
                    val uiLocale = io.github.lewin671.remoteagent.ui.LocalMessageLocale.current
                    LaunchedEffect(coreHost, uiLocale) {
                        coreHost.setUiLocale(uiLocale)
                    }
                    val appRoot by coreHost.appRootView.collectAsState()
                    val remote by app.remote.collectAsState()
                    val r = remote
                    val cacheReady = if (r != null) r.bootstrapped.collectAsState().value else false
                    when (appRoot.stage) {
                        io.github.lewin671.remoteagent.core.proto.AppRootStage.APP_ROOT_STAGE_BOOTSTRAP_ERROR ->
                            PageWall {
                                io.github.lewin671.remoteagent.ui.AccountLoadFailure(
                                    error = appRoot.bootstrapError,
                                    coreHost = coreHost,
                                )
                            }
                        io.github.lewin671.remoteagent.core.proto.AppRootStage.APP_ROOT_STAGE_RETAINED_DENIED ->
                            PageWall {
                                io.github.lewin671.remoteagent.ui.RetainedDeniedScreen(
                                    view = appRoot.retainedDenied,
                                    coreHost = coreHost,
                                )
                            }
                        io.github.lewin671.remoteagent.core.proto.AppRootStage.APP_ROOT_STAGE_ONBOARDING ->
                            PageWall {
                                io.github.lewin671.remoteagent.ui.JoinScreen(app, coreHost)
                            }
                        io.github.lewin671.remoteagent.core.proto.AppRootStage.APP_ROOT_STAGE_REMOVED ->
                            PageWall {
                                io.github.lewin671.remoteagent.ui.RemovedScreen(
                                    view = appRoot.removed,
                                    coreHost = coreHost,
                                    remote = r,
                                )
                            }
                        io.github.lewin671.remoteagent.core.proto.AppRootStage.APP_ROOT_STAGE_READY -> {
                            if (r == null || !cacheReady) {
                                io.github.lewin671.remoteagent.ui.StartupShell(null)
                            } else {
                                Main(r)
                            }
                        }
                        else -> io.github.lewin671.remoteagent.ui.StartupShell(null)
                    }
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        target(intent)?.let { openSession.value = it }
        parseLaunchMachineStatus(intent)?.let { openMachineStatus.value = it }
        if (intent.getBooleanExtra(Notifier.EXTRA_SECURITY, false))
            openDevices.value = true
    }

    private fun target(i: Intent?): Pair<String, String?>? =
        parseLaunchSessionTarget(i)?.let { parsed ->
            openScheduled.value = parsed.scheduled
            if (parsed.scheduleSeq > 0) {
                io.github.lewin671.remoteagent.ui.ScheduleJump.requested[parsed.sessionId] = parsed.scheduleSeq
            }
            parsed.sessionId to parsed.approvalId
        }

    @Composable
    private fun Main(remote: Remote) {
        val nav = rememberNavController()
        val focus = LocalFocusManager.current
        val keyboard = androidx.compose.ui.platform.LocalSoftwareKeyboardController.current
        val currentFocus by rememberUpdatedState(focus)
        val currentKeyboard by rememberUpdatedState(keyboard)
        val leave = remember {
            { io.github.lewin671.remoteagent.ui.dismissPageInput(currentFocus, currentKeyboard) }
        }
        // Start dismissing input and navigating in the same callback; neither waits for the IME.
        val actions = remember(nav, remote, leave) { buildNav(nav, remote, leave) }
        val wideProjectHandler = remember { mutableStateOf<((String) -> Unit)?>(null) }
        val setWideProjectHandler: (((String) -> Unit)?) -> Unit = remember { { wideProjectHandler.value = it } }
        val wideScheduleHandler = remember { mutableStateOf<((String?) -> Unit)?>(null) }
        val setWideScheduleHandler: (((String?) -> Unit)?) -> Unit = remember { { wideScheduleHandler.value = it } }
        val target by openSession
        // A scheduled tap's approval opens only after the core has routed the tap
        // (resolved or timed out), so the approval page lands on top of it.
        val tapApproval = remember { mutableStateOf<Pair<String, String>?>(null) }
        LaunchedEffect(openDevices.value) {
            if (openDevices.value) {
                actions.devices()
                openDevices.value = false
            }
        }
        val machineStatus by openMachineStatus
        LaunchedEffect(machineStatus) {
            machineStatus?.let {
                actions.machineStatus(it)
                openMachineStatus.value = null
            }
        }
        LaunchedEffect(target) {
            target?.let { (sid, approval) ->
                val scheduled = openScheduled.value
                if (scheduled) {
                    tapApproval.value = approval?.let { sid to it }
                    val seq = io.github.lewin671.remoteagent.ui.ScheduleJump.requested.remove(sid) ?: 0L
                    remote.coreHost.resolveNotificationTap(
                        sessionId = sid,
                        scheduleSeq = seq,
                    )
                } else {
                    actions.session(sid)
                    if (approval != null) actions.approval(sid, approval)
                }
                openScheduled.value = false
                openSession.value = null
            }
        }
        CompositionLocalProvider(LocalRemote provides remote, LocalNav provides actions) {
            val entry by nav.currentBackStackEntryAsState()
            val route = entry?.destination?.route
            LaunchedEffect(remote) {
                launch {
                    remote.coreHost.prepareCleanupEvents.collect { eff ->
                        val prompt = io.github.lewin671.remoteagent.ui.resolveCoreText(this@MainActivity, eff.promptText)
                        if (eff.needsDirectoryPicker) {
                            io.github.lewin671.remoteagent.ui.CleanupDraft.hold(eff.machineId, prompt)
                            actions.newProject()
                        } else {
                            val scope = io.github.lewin671.remoteagent.core.newSessionDraftScope(eff.projectKey)
                            remote.appendDraftText(scope, eff.machineId, prompt)
                            remote.coreHost.openNewSession(eff.projectKey)
                            remote.coreHost.selectNewSessionMachine(eff.machineId)
                            actions.projectNew(eff.projectKey)
                        }
                    }
                }
                launch {
                    remote.scheduleNavigationEvents.collect { eff ->
                        val curRoute = nav.currentBackStackEntry?.destination?.route
                        when (eff.route) {
                            io.github.lewin671.remoteagent.core.proto.ScheduleNavigateRoute.SCHEDULE_NAVIGATE_ROUTE_LIST -> {
                                val wideSchedule = wideScheduleHandler.value
                                if (curRoute == "schedules" && wideSchedule != null) {
                                    leave()
                                    wideSchedule(null)
                                } else {
                                    actions.schedules()
                                }
                            }
                            io.github.lewin671.remoteagent.core.proto.ScheduleNavigateRoute.SCHEDULE_NAVIGATE_ROUTE_DETAIL -> {
                                routeScheduleDetailNavigation(
                                    currentRoute = curRoute,
                                    machineId = eff.machineId,
                                    taskId = eff.taskId,
                                    wideOpenSchedule = wideScheduleHandler.value,
                                    leave = leave,
                                    popNewTask = { nav.popBackStack() },
                                    openFullDetail = { m, id -> actions.task(m, id) },
                                )
                            }
                            io.github.lewin671.remoteagent.core.proto.ScheduleNavigateRoute.SCHEDULE_NAVIGATE_ROUTE_SESSION -> {
                                if (eff.firstSeq > 0L) actions.scheduledSession(eff.sessionId, eff.firstSeq.toLong())
                                else actions.session(eff.sessionId)
                            }
                            io.github.lewin671.remoteagent.core.proto.ScheduleNavigateRoute.SCHEDULE_NAVIGATE_ROUTE_CLOSE_FORM -> {
                                val wideSchedule = wideScheduleHandler.value
                                if (curRoute == "schedules" && wideSchedule != null) {
                                    leave()
                                    wideSchedule(null)
                                } else if (curRoute?.startsWith("newtask") == true) {
                                    nav.popBackStack()
                                }
                                return@collect
                            }
                            else -> return@collect
                        }
                        tapApproval.value?.let { (sid, approval) ->
                            tapApproval.value = null
                            actions.approval(sid, approval)
                        }
                    }
                }
                remote.coreNavigation.collect { eff ->
                    when (eff.route) {
                        io.github.lewin671.remoteagent.core.proto.NavigateRoute.NAVIGATE_ROUTE_SESSION -> {
                            actions.startedSession(eff.sessionId)
                        }
                        io.github.lewin671.remoteagent.core.proto.NavigateRoute.NAVIGATE_ROUTE_PROJECT -> {
                            val current = nav.currentBackStackEntry
                            routeCoreProjectNavigation(
                                currentRoute = current?.destination?.route,
                                currentDestinationId = current?.destination?.id,
                                projectKey = eff.projectKey,
                                wideOpenProject = wideProjectHandler.value,
                                leave = leave,
                            ) { targetRoute, popId ->
                                nav.navigate(targetRoute) {
                                    if (popId != null) popUpTo(popId) { inclusive = true }
                                }
                            }
                        }
                        else -> {}
                    }
                }
            }
            LaunchedEffect(route) {
                if (route != null && route != "session/{id}" && route != "task/{machine}/{id}") {
                    remote.coreHost.openScheduleList(true)
                }
            }
            io.github.lewin671.remoteagent.push.AskForNotifications(
                account = remote,
                takeAsk = {
                    val app = RaApp.instance
                    io.github.lewin671.remoteagent.push.Push.shouldAsk(app) && app.prefs.takeNotificationAsk()
                },
                onGranted = { remote.coreHost.reportNotificationPrefs(applyPush = true) },
            )
            VisiblePushSession(
                RaApp.instance,
                entry?.takeIf { route == "session/{id}" }?.arguments?.getString("id"),
            )
            NavHost(
                nav,
                "home",
                Modifier.fillMaxSize(),
                enterTransition = { pageEnter(initialState, targetState) },
                exitTransition = { pageExit(initialState, targetState) },
                popEnterTransition = { pagePopEnter(initialState, targetState) },
                popExitTransition = { pagePopExit(initialState, targetState) },
            ) {
                composable("home") {
                    io.github.lewin671.remoteagent.ui.HomeOrWide(onProjectRoute = setWideProjectHandler)
                }
                composable("schedules") { io.github.lewin671.remoteagent.ui.SchedulesScreen(onScheduleRoute = setWideScheduleHandler) }
                page(nav, "task/{machine}/{id}") { io.github.lewin671.remoteagent.ui.ScheduleDetailScreen(it.arguments?.getString("machine").orEmpty(), it.arguments?.getString("id").orEmpty()) }
                page(nav, "newtask") { io.github.lewin671.remoteagent.ui.NewScheduleScreen() }
                page(nav, "settings", wall = io.github.lewin671.remoteagent.ui.WallKind.HOME) { SettingsScreen() }
                page(nav, "notifications") { io.github.lewin671.remoteagent.ui.NotificationsScreen() }
                page(nav, "session/{id}", safeArea = false) { SessionScreen(it.arguments?.getString("id").orEmpty()) }
                page(nav, "project/{key}?focus={focus}") {
                    ProjectScreen(
                        it.arguments?.getString("key").orEmpty(),
                        it.arguments?.getString("focus") == "1",
                    )
                }
                page(nav, "device/{id}?connection={connection}&agent={agent}") {
                    val agentNum = it.arguments?.getString("agent")?.toIntOrNull() ?: 0
                    val initialAgent = io.github.lewin671.remoteagent.proto.Agent.forNumber(agentNum)
                        ?.takeIf { a -> a != io.github.lewin671.remoteagent.proto.Agent.AGENT_UNSPECIFIED }
                    DeviceScreen(
                        it.arguments?.getString("id").orEmpty(),
                        openDirect = it.arguments?.getString("connection") == "1",
                        initialAgent = initialAgent,
                    )
                }
                page(nav, "device/{id}/storage") {
                    io.github.lewin671.remoteagent.ui.MachineAttachmentStorageScreen(
                        it.arguments?.getString("id").orEmpty(),
                    )
                }
                page(nav, "machine/{id}") { io.github.lewin671.remoteagent.ui.MachineStatusScreen(it.arguments?.getString("id").orEmpty()) }
                page(nav, "pair?replace={replace}") {
                    PairScreen(it.arguments?.getString("replace").orEmpty())
                }
                page(nav, "recovery") { RecoveryScreen() }
                page(nav, "approval/{sid}/{aid}") {
                    ApprovalPage(
                        it.arguments?.getString("sid").orEmpty(),
                        it.arguments?.getString("aid").orEmpty(),
                    )
                }
                page(nav, "plan/{sid}") { PlanPage(it.arguments?.getString("sid").orEmpty()) }
                page(nav, "newproject") { NewProjectScreen() }
                page(nav, "projects?machine={machine}") {
                    ManageProjectsScreen(it.arguments?.getString("machine").orEmpty())
                }
                page(nav, "quota/{id}") {
                    io.github.lewin671.remoteagent.ui.QuotaScreen(
                        it.arguments?.getString("id").orEmpty(),
                    )
                }
                page(nav, "usage/{id}?agent={agent}&model={model}") {
                    val agentNum = it.arguments?.getString("agent")?.toIntOrNull() ?: 0
                    val focusAgent = io.github.lewin671.remoteagent.proto.Agent.forNumber(agentNum)
                        ?: io.github.lewin671.remoteagent.proto.Agent.AGENT_UNSPECIFIED
                    io.github.lewin671.remoteagent.ui.UsageScreen(
                        machineId = it.arguments?.getString("id").orEmpty(),
                        focusAgent = focusAgent,
                        focusModel = it.arguments?.getString("model").orEmpty(),
                    )
                }
                page(nav, "question/{sid}/{qid}") {
                    io.github.lewin671.remoteagent.ui.QuestionPage(
                        it.arguments?.getString("sid").orEmpty(),
                        it.arguments?.getString("qid").orEmpty(),
                    )
                }
                page(nav, "image/{sid}/{seq}/{i}") {
                    io.github.lewin671.remoteagent.ui.ImageViewer(
                        it.arguments?.getString("sid").orEmpty(),
                        it.arguments?.getString("seq")?.toLongOrNull() ?: 0,
                        it.arguments?.getString("i")?.toIntOrNull() ?: 0,
                    )
                }
                page(nav, "licenses") { io.github.lewin671.remoteagent.ui.LicensesPage() }
                page(nav, "phonestorage") { io.github.lewin671.remoteagent.ui.PhoneImageStoragePage() }
                page(nav, "devices") { io.github.lewin671.remoteagent.ui.DevicesScreen() }
                page(nav, "client/{id}") {
                    io.github.lewin671.remoteagent.ui.ClientScreen(
                        it.arguments?.getString("id").orEmpty(),
                    )
                }
            }
        }
    }

    private fun buildNav(nav: NavHostController, remote: Remote, leave: () -> Unit): Nav {
        // The page already on top is not opened over itself, so a double tap opens one.
        fun go(route: String) {
            leave()
            nav.navigate(route) { launchSingleTop = true }
        }
        val task: (String, String) -> Unit = { machine, id ->
            val safeMachine = sanitizeRouteExtra(machine)
            val safeId = sanitizeRouteExtra(id)
            if (safeMachine != null && safeId != null) {
                val current = nav.currentBackStackEntry
                val sid = current?.arguments?.getString("id")
                if (current?.destination?.route == "session/{id}" &&
                    sid != null && remote.currentSessionView(sid)?.header?.taskOwned == true
                ) {
                    leave()
                    nav.popBackStack()
                }
                val currentTask = nav.currentBackStackEntry
                if (currentTask?.destination?.route != "task/{machine}/{id}" || currentTask.arguments?.getString("id") != safeId || currentTask.arguments?.getString("machine") != safeMachine) {
                    go("task/${routeArg(safeMachine)}/${routeArg(safeId)}")
                }
            }
        }
        return Nav(
            back = {
                leave()
                if (!nav.popBackStack()) finish()
            },
            session = { sid -> sessionRoute(sid)?.let { go(it) } },
            project = { go("project/${routeArg(it)}") },
            projectNew = { go("project/${routeArg(it)}?focus=1") },
            // Home is the root: going there is going back, and it keeps its place.
            home = {
                leave()
                if (!nav.popBackStack("home", inclusive = false)) nav.navigate("home")
            },
            settings = { go("settings") },
            schedules = {
                leave()
                if (!nav.popBackStack("schedules", inclusive = false)) nav.navigate("schedules") { popUpTo("home"); launchSingleTop = true }
            },
            task = task,
            leaveRun = { machine, id ->
                if (nav.previousBackStackEntry?.destination?.route == "schedules") {
                    leave()
                    nav.popBackStack()
                } else task(machine, id)
            },
            newTask = { go("newtask") },
            startedSession = { sid ->
                sessionRoute(sid)?.let { targetRoute ->
                    leave()
                    val page = nav.currentBackStackEntry
                    val route = page?.destination?.route.orEmpty()
                    nav.navigate(targetRoute) {
                        launchSingleTop = true
                        if (route.startsWith("project/")) popUpTo(page!!.destination.id) { inclusive = true }
                    }
                }
            },
            scheduledSession = { sid, seq ->
                sessionRoute(sid)?.let { targetRoute ->
                    io.github.lewin671.remoteagent.ui.ScheduleJump.requested[sid] = seq
                    go(targetRoute)
                }
            },
            device = { id -> sanitizeRouteExtra(id)?.let { go("device/${routeArg(it)}") } },
            deviceConnection = { id -> sanitizeRouteExtra(id)?.let { go("device/${routeArg(it)}?connection=1") } },
            deviceForAgent = { id, agent ->
                sanitizeRouteExtra(id)?.let { safeId ->
                    if (agent != io.github.lewin671.remoteagent.proto.Agent.AGENT_UNSPECIFIED &&
                        agent != io.github.lewin671.remoteagent.proto.Agent.UNRECOGNIZED
                    ) {
                        go("device/${routeArg(safeId)}?agent=${agent.number}")
                    } else {
                        go("device/${routeArg(safeId)}")
                    }
                }
            },
            machineStatus = { id -> machineStatusRoute(id)?.let { go(it) } },
            deviceStorage = { id -> sanitizeRouteExtra(id)?.let { go("device/${routeArg(it)}/storage") } },
            notifications = { go("notifications") },
            cleanup = { machine -> remote.coreHost.prepareCleanupSession(machine) },
            pair = { go("pair") },
            rejoin = { go("pair?replace=${routeArg(it)}") },
            recovery = { go("recovery") },
            approval = { sid, aid -> approvalRoute(sid, aid)?.let { go(it) } },
            plan = { sid -> sanitizeRouteExtra(sid)?.let { go("plan/${routeArg(it)}") } },
            newProject = { go("newproject") },
            manageProjects = { go("projects") },
            manageMachineProjects = { machineId ->
                if (machineId.isNotEmpty()) go("projects?machine=${routeArg(machineId)}")
                else go("projects")
            },
            devices = { go("devices") },
            quota = { id -> sanitizeRouteExtra(id)?.let { go("quota/${routeArg(it)}") } },
            question = { sid, qid ->
                val safeSid = sanitizeRouteExtra(sid)
                val safeQid = sanitizeRouteExtra(qid)
                if (safeSid != null && safeQid != null) go("question/${routeArg(safeSid)}/${routeArg(safeQid)}")
            },
            image = { sid, seq, i -> sanitizeRouteExtra(sid)?.let { go("image/${routeArg(it)}/$seq/$i") } },
            client = { id -> sanitizeRouteExtra(id)?.let { go("client/${routeArg(it)}") } },
            licenses = { go("licenses") },
            phoneStorage = { go("phonestorage") },
            sessionTerminal = { sid ->
                sessionRoute(sid)?.let { targetRoute ->
                    OpenTerminal.requested[sid] = true
                    go(targetRoute)
                }
            },
            openUsage = { machine, agent, model ->
                sanitizeRouteExtra(machine)?.let { safeMachine ->
                    go("usage/${routeArg(safeMachine)}?agent=${agent.number}&model=${routeArg(model)}")
                }
            },
        )
    }

    companion object {
        const val EXTRA_SESSION = "session"
    }
}

/**
 * A project key, which is an absolute path, as one route segment: percent-encoded as a URI, so
 * Navigation's own decoding gives the path back (architecture §8). Everything but unreserved
 * characters is escaped, including "/", "%", "+", "?" and "&".
 */
fun routeArg(s: String): String = buildString {
    for (b in s.toByteArray(Charsets.UTF_8)) {
        val c = b.toInt() and 0xff
        if (c.toChar().let { it in 'A'..'Z' || it in 'a'..'z' || it in '0'..'9' || it in "-._~" })
            append(c.toChar())
        else append('%').append("0123456789ABCDEF"[c shr 4]).append("0123456789ABCDEF"[c and 15])
    }
}

/** Rejects blank, dot-segment, or control-character strings from external Intent extras before routing. */
internal fun sanitizeRouteExtra(raw: String?): String? {
    if (raw.isNullOrBlank()) return null
    if (raw == "." || raw == "..") return null
    if (raw.any { it.isISOControl() }) return null
    return raw
}

internal data class LaunchSessionTarget(
    val sessionId: String,
    val approvalId: String?,
    val scheduled: Boolean,
    val scheduleSeq: Long,
)

internal fun parseLaunchMachineStatus(intent: Intent?): String? =
    sanitizeRouteExtra(intent?.getStringExtra(Notifier.EXTRA_MACHINE_STATUS))

internal fun parseLaunchSessionTarget(intent: Intent?): LaunchSessionTarget? {
    // A disk notification names a computer, not a session.
    if (intent == null || intent.hasExtra(Notifier.EXTRA_MACHINE_STATUS)) return null
    val sessionId = sanitizeRouteExtra(intent.getStringExtra(MainActivity.EXTRA_SESSION)) ?: return null
    val rawApproval = intent.getStringExtra(Notifier.EXTRA_APPROVAL)
    val approvalId = if (rawApproval != null) sanitizeRouteExtra(rawApproval) else null
    return LaunchSessionTarget(
        sessionId = sessionId,
        approvalId = approvalId,
        scheduled = intent.getBooleanExtra(Notifier.EXTRA_SCHEDULED, false),
        scheduleSeq = intent.getLongExtra(Notifier.EXTRA_SCHEDULE_SEQ, 0L).coerceAtLeast(0L),
    )
}

internal fun sessionRoute(sid: String): String? =
    sanitizeRouteExtra(sid)?.let { "session/${routeArg(it)}" }

internal fun machineStatusRoute(machineId: String): String? =
    sanitizeRouteExtra(machineId)?.let { "machine/${routeArg(it)}" }

internal fun approvalRoute(sid: String, aid: String): String? {
    val safeSid = sanitizeRouteExtra(sid) ?: return null
    val safeAid = sanitizeRouteExtra(aid) ?: return null
    return "approval/${routeArg(safeSid)}/${routeArg(safeAid)}"
}

internal fun routeCoreProjectNavigation(
    currentRoute: String?,
    currentDestinationId: Int?,
    projectKey: String,
    wideOpenProject: ((String) -> Unit)?,
    leave: () -> Unit,
    navigateProject: (route: String, popDestinationId: Int?) -> Unit,
) {
    if (currentRoute == "home" && wideOpenProject != null) {
        leave()
        wideOpenProject(projectKey)
        return
    }
    leave()
    val popId = if (currentRoute == "newproject" || currentRoute?.startsWith("project/") == true) {
        currentDestinationId
    } else {
        null
    }
    navigateProject("project/${routeArg(projectKey)}?focus=1", popId)
}

// Page transitions (design-system §4 动效, 慢). A page slides in from the right over the one it covers,
// which drifts a quarter of the way left; back plays it in reverse, a little quicker. Pages are
// opaque, so two never show through each other. Switching tabs swaps in place, and the image viewer
// fades over the page it opens from. With animations reduced the slides become short fades.
private val viewerFade get() = Motion.fadeInSpec(Motion.BASE)
private val pageFade get() = Motion.fadeInSpec(Motion.SLOW)
private fun <T> slideIn(): FiniteAnimationSpec<T> = Motion.enter(Motion.SLOW)
private fun <T> slideOut(): FiniteAnimationSpec<T> = Motion.exit(Motion.SLOW)
private val tabRoutes = setOf("home", "schedules")

private fun tabSwitch(from: NavBackStackEntry, to: NavBackStackEntry) =
    from.destination.route in tabRoutes && to.destination.route in tabRoutes

@Composable
private fun PageWall(
    wall: io.github.lewin671.remoteagent.ui.WallKind = io.github.lewin671.remoteagent.ui.WallKind.HOME,
    safeArea: Boolean = true,
    forceOwnWall: Boolean = false,
    content: @Composable () -> Unit,
) {
    io.github.lewin671.remoteagent.ui.WallBox(
        if (io.github.lewin671.remoteagent.ui.wideWindow()) io.github.lewin671.remoteagent.ui.WallKind.WIDE else wall,
        Modifier.fillMaxSize(),
        forceOwnWall = forceOwnWall,
    ) {
        if (safeArea) {
            io.github.lewin671.remoteagent.ui.AppSafeArea { content() }
        } else {
            content()
        }
    }
}

/**
 * Every page paints its own opaque wall edge-to-edge (`wallHome` for Settings, `wallRead` for
 * second-level pages, `wallWide` on wide windows), so two pages never show through each other
 * during push, pop or predictive-back transitions.
 */
private fun NavGraphBuilder.page(
    nav: NavHostController,
    route: String,
    wall: io.github.lewin671.remoteagent.ui.WallKind = io.github.lewin671.remoteagent.ui.WallKind.READ,
    safeArea: Boolean = true,
    content: @Composable (NavBackStackEntry) -> Unit,
) = composable(route) { entry ->
    val actions = LocalNav.current
    val own = remember(actions, entry.id) { actions.forPage { nav.currentBackStackEntry?.id == entry.id } }
    CompositionLocalProvider(LocalNav provides own) {
        PageWall(wall = wall, safeArea = safeArea, forceOwnWall = true) { content(entry) }
    }
}

private fun viewer(e: NavBackStackEntry) = e.destination.route?.startsWith("image/") == true

/** Whole-page editors need a transition independent of the changing IME height. */
private fun rises(e: NavBackStackEntry) = e.destination.route.let {
    it != null && (it.startsWith("project/") || it.startsWith("newtask"))
}

// Fade through the app background: the two opaque pages never paint their text together.
// A vertical slide would change distance halfway through as the IME resizes the editor.
private fun editorEnter(): EnterTransition = if (Motion.reduced) EnterTransition.None else
    fadeIn(tween(Motion.FAST, delayMillis = Motion.BASE - Motion.FAST, easing = Motion.Decelerate))

private fun editorExit(): ExitTransition = if (Motion.reduced) ExitTransition.None else
    fadeOut(tween(Motion.BASE - Motion.FAST, easing = Motion.Accelerate))

private fun pageEnter(from: NavBackStackEntry, to: NavBackStackEntry): EnterTransition =
    when {
        tabSwitch(from, to) -> EnterTransition.None
        viewer(to) -> fadeIn(viewerFade)
        rises(to) -> editorEnter()
        Motion.reduced -> fadeIn(pageFade)
        else -> slideInHorizontally(slideIn()) { it }
    }

private fun pageExit(from: NavBackStackEntry, to: NavBackStackEntry): ExitTransition =
    when {
        tabSwitch(from, to) -> ExitTransition.None
        // Stays as it is under the viewer fading in.
        viewer(to) -> fadeOut(viewerFade, targetAlpha = 1f)
        rises(to) -> editorExit()
        Motion.reduced -> fadeOut(pageFade, targetAlpha = 1f)
        else -> slideOutHorizontally(slideIn()) { -it / 4 }
    }

private fun pagePopEnter(from: NavBackStackEntry, to: NavBackStackEntry): EnterTransition =
    when {
        tabSwitch(from, to) || viewer(from) -> EnterTransition.None
        rises(from) -> editorEnter()
        Motion.reduced -> fadeIn(pageFade)
        else -> slideInHorizontally(slideIn()) { -it / 4 }
    }

private fun pagePopExit(from: NavBackStackEntry, to: NavBackStackEntry): ExitTransition =
    when {
        tabSwitch(from, to) -> ExitTransition.None
        viewer(from) -> fadeOut(Motion.fadeOutSpec(Motion.BASE))
        rises(from) -> editorExit()
        Motion.reduced -> fadeOut(Motion.fadeOutSpec(Motion.SLOW))
        else -> slideOutHorizontally(slideOut()) { it }
    }

internal fun routeScheduleDetailNavigation(
    currentRoute: String?,
    machineId: String,
    taskId: String,
    wideOpenSchedule: ((String?) -> Unit)?,
    leave: () -> Unit,
    popNewTask: () -> Unit,
    openFullDetail: (String, String) -> Unit,
) {
    if (currentRoute == "schedules" && wideOpenSchedule != null) {
        leave()
        wideOpenSchedule("t:$machineId:$taskId")
        return
    }
    if (currentRoute?.startsWith("newtask") == true) {
        popNewTask()
    }
    openFullDetail(machineId, taskId)
}

internal fun launchThemeResId(palette: io.github.lewin671.remoteagent.ui.PaletteId): Int = when (palette) {
    io.github.lewin671.remoteagent.ui.PaletteId.MONO -> R.style.Theme_RemoteAgent_Launch_Mono
    io.github.lewin671.remoteagent.ui.PaletteId.NAVY -> R.style.Theme_RemoteAgent_Launch_Navy
    io.github.lewin671.remoteagent.ui.PaletteId.TEAL -> R.style.Theme_RemoteAgent_Launch_Teal
    io.github.lewin671.remoteagent.ui.PaletteId.GREEN -> R.style.Theme_RemoteAgent_Launch_Green
    io.github.lewin671.remoteagent.ui.PaletteId.WINE -> R.style.Theme_RemoteAgent_Launch_Wine
}

internal fun applySplashScreenPalette(
    activity: android.app.Activity,
    palette: io.github.lewin671.remoteagent.ui.PaletteId,
) {
    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
        activity.splashScreen.setSplashScreenTheme(launchThemeResId(palette))
    }
}

internal fun androidDeviceDescription(context: android.content.Context): String {
    val phone = runCatching {
        android.provider.Settings.Global.getString(
            context.contentResolver,
            android.provider.Settings.Global.DEVICE_NAME,
        )?.trim().orEmpty()
    }.getOrDefault("").ifEmpty { Build.MODEL }
    return "Android ${Build.VERSION.RELEASE} · $phone"
}