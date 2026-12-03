package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import io.github.lewin671.remoteagent.R
import io.github.lewin671.remoteagent.core.MessageResolver
import io.github.lewin671.remoteagent.core.UiMessages

/** Fonts bundled in the app, each with its SIL OFL 1.1 text from res/raw. */
private fun bundledFonts(copy: MessageResolver) =
    listOf(
        Triple("Inter", copy(UiMessages.settingsAndroidLatinTextAndNumbersInTheInterface()), R.raw.ofl_inter),
        Triple(
            "JetBrains Mono",
            copy(UiMessages.settingsAndroidCodePathsCommandsAndTerminal()),
            R.raw.ofl_jetbrains_mono,
        ),
        Triple(
            copy(UiMessages.settingsAndroidSarasaFixedScSymbolSubset()),
            copy(UiMessages.settingsAndroidTerminalSymbols()),
            R.raw.ofl_sarasa_gothic,
        ),
    )

/** The icons, drawn from Lucide's paths, with its ISC text from res/raw. */
private fun bundledIcons(copy: MessageResolver) =
    listOf(
        Triple("Lucide", copy(UiMessages.settingsAndroidInterfaceIcons()), R.raw.isc_lucide),
    )

/** Core native libraries bundled in libgojni.so, each with its BSD-3-Clause text from res/raw. */
private fun bundledCoreLibraries(copy: MessageResolver) =
    listOf(
        Triple(
            "The Go Programming Language",
            copy(UiMessages.settingsAndroidGoRuntimeAndStandardLibrary()),
            R.raw.bsd3_go,
        ),
        Triple(
            "Protocol Buffers for Go (google.golang.org/protobuf)",
            copy(UiMessages.settingsAndroidCoreProtobufEncoding()),
            R.raw.bsd3_protobuf_go,
        ),
    )

@Composable
fun LicensesPage(onBack: () -> Unit) {
    val copy = uiText()
    val p = pal
    val res = LocalContext.current.resources
    var open by remember { mutableStateOf<Int?>(null) }
    CompositionLocalProvider(LocalOnSoft provides false) {
        Column(Modifier.fillMaxSize().background(p.paper)) {
            PageBar(copy(UiMessages.settingsAndroidOpenSourceLicenses()), onBack)
            Column(Modifier.verticalScrollFaded()) {
                for ((label, items) in
                    listOf(
                        copy(UiMessages.settingsAndroidFontsSilOpenFontLicense11()) to bundledFonts(copy),
                        copy(UiMessages.settingsAndroidIconsIscLicense()) to bundledIcons(copy),
                        copy(UiMessages.settingsAndroidCoreLibrariesBsd3Clause()) to bundledCoreLibraries(copy),
                    )) {
                    GLabel(label)
                    Group(
                        rows =
                            items.map { (name, use, id) ->
                                @Composable {
                                    GRow(
                                        name,
                                        use,
                                        onClick = { open = if (open == id) null else id },
                                    )
                                }
                            },
                    )
                    // The text opens under the group its row is in.
                    open
                        ?.takeIf { id -> items.any { it.third == id } }
                        ?.let { id ->
                            val text =
                                remember(id) {
                                    res.openRawResource(id).bufferedReader().use { it.readText() }
                                }
                            Text(
                                text,
                                style = T.s12,
                                color = p.ink,
                                modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
                            )
                        }
                }
                Spacer(Modifier.height(24.dp))
            }
        }
    }
}
