package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.Composable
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

/**
 * A licence's text as a phone shows it: the files are wrapped at about 75 characters, so a full line that goes on runs
 * into the next. Short lines, blank ones, list items and each copyright line stay as written.
 */
private fun unwrapped(text: String): String {
    val lines = text.lines().map { it.trim() }
    val item = Regex("""^(Copyright|#|---|[*•-]|\(?(\d{1,3}|[a-z]|[ivx]{1,4})[.)]\s)""")
    return buildString {
        lines.forEachIndexed { i, line ->
            append(line)
            val next = lines.getOrNull(i + 1) ?: return@forEachIndexed
            append(if (line.length >= 55 && next.isNotEmpty() && !item.containsMatchIn(next)) " " else "\n")
        }
    }
}

@Composable
fun LicensesPage() {
    val copy = uiText()
    val res = LocalContext.current.resources
    var open by remember { mutableStateOf<Triple<String, String, Int>?>(null) }
    PageScaffold(copy(UiMessages.settingsAndroidOpenSourceLicenses())) {
        Column(Modifier.weight(1f).settingsReadableColumn().verticalScrollFaded()) {
            for ((label, items) in
                listOf(
                    copy(UiMessages.settingsAndroidFontsSilOpenFontLicense11()) to bundledFonts(copy),
                    copy(UiMessages.settingsAndroidIconsIscLicense()) to bundledIcons(copy),
                    copy(UiMessages.settingsAndroidCoreLibrariesBsd3Clause()) to bundledCoreLibraries(copy),
                )) {
                SectionLabel(label)
                Group(rows = items.map { item -> @Composable { GRow(item.first, sub = item.second, chevron = true, onClick = { open = item }) } })
            }
            Spacer(Modifier.height(24.dp))
        }
    }
    open?.let { (name, _, id) ->
        val text = remember(id) { unwrapped(res.openRawResource(id).bufferedReader().use { it.readText() }) }
        Sheet(onClose = { open = null }) {
            SheetHead(name, copy(UiMessages.commonDone()), { open = null })
            Prose(text)
        }
    }
}
