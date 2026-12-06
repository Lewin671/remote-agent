package io.github.lewin671.remoteagent.ui

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.unit.dp

/** Vector icons matching the exact geometry and stroke widths in the shared-file design draft. */
internal object SharedFileIcons {
    val Video = strokeIcon(
        "SharedFileVideo",
        1.8f,
        "M5.5 6h7a3 3 0 0 1 3 3v6a3 3 0 0 1-3 3h-7a3 3 0 0 1-3-3V9a3 3 0 0 1 3-3z",
        "m15.5 10.6 4.7-2.9a.6.6 0 0 1 .9.5v7.6a.6.6 0 0 1-.9.5l-4.7-2.9",
    )
    val Image = strokeIcon(
        "SharedFileImage",
        1.8f,
        "M6.5 3.5h11A3.5 3.5 0 0 1 21 7v10a3.5 3.5 0 0 1-3.5 3.5h-11A3.5 3.5 0 0 1 3 17V7A3.5 3.5 0 0 1 6.5 3.5z",
        "M8.8 9.2m-1.7 0a1.7 1.7 0 1 0 3.4 0a1.7 1.7 0 1 0 -3.4 0",
        "m21 15.5-4.3-4.3a1.5 1.5 0 0 0-2.1 0L5.5 20.3",
    )
    val Audio = strokeIcon(
        "SharedFileAudio",
        1.8f,
        "M9 18V5l12-2v13",
        "M6 18m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0",
        "M18 16m-3 0a3 3 0 1 0 6 0a3 3 0 1 0 -6 0",
    )
    val Zip = strokeIcon(
        "SharedFileZip",
        1.8f,
        "M7.5 3h9A3.5 3.5 0 0 1 20 6.5v11a3.5 3.5 0 0 1-3.5 3.5h-9A3.5 3.5 0 0 1 4 17.5v-11A3.5 3.5 0 0 1 7.5 3z",
        "M12 3v2.5M12 8v2.5M12 13v2.5",
    )
    val Doc = strokeIcon(
        "SharedFileDoc",
        1.8f,
        "M14 2.8H8a2.5 2.5 0 0 0-2.5 2.5v13.4A2.5 2.5 0 0 0 8 21.2h8a2.5 2.5 0 0 0 2.5-2.5V7.3z",
        "M14 2.8v4.5h4.5",
    )
    val Down = strokeIcon("SharedFileDown", 2.4f, "M12 5v13m0 0-5-5m5 5 5-5")
    val Pause = strokeIcon("SharedFilePause", 1.9f, "M9 5v14", "M15 5v14")
    val Close = strokeIcon("SharedFileClose", 1.9f, "M6 6l12 12", "M18 6L6 18")
    val Share = strokeIcon(
        "SharedFileShare",
        1.8f,
        "M12 14.5V3.5m0 0L8.2 7.3M12 3.5l3.8 3.8M6 11.5v7a2 2 0 0 0 2 2h8a2 2 0 0 0 2-2v-7",
    )
    val Save = strokeIcon(
        "SharedFileSave",
        1.8f,
        "M12 3.5v11m0 0-4-4m4 4 4-4M4.5 15.5v3a2 2 0 0 0 2 2h11a2 2 0 0 0 2-2v-3",
    )
    val OpenWith = strokeIcon(
        "SharedFileOpenWith",
        1.8f,
        "M15 3h6v6",
        "M10 14 21 3",
        "M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6",
    )
    val Trash = strokeIcon(
        "SharedFileTrash",
        1.8f,
        "M4.5 6.5h15M9.5 6.5v-2h5v2M6.5 6.5l.9 12.6a1.5 1.5 0 0 0 1.5 1.4h6.2a1.5 1.5 0 0 0 1.5-1.4l.9-12.6",
    )
    val PlayFilled: ImageVector = ImageVector.Builder(
        name = "SharedFilePlayFilled",
        defaultWidth = 24.dp,
        defaultHeight = 24.dp,
        viewportWidth = 24f,
        viewportHeight = 24f,
    ).addPath(
        addPathNodes("M8 5.2v13.6a.8.8 0 0 0 1.2.7l11-6.8a.8.8 0 0 0 0-1.4l-11-6.8A.8.8 0 0 0 8 5.2z"),
        fill = SolidColor(Color.White),
    ).build()

    private fun strokeIcon(name: String, strokeWidth: Float, vararg paths: String): ImageVector =
        ImageVector.Builder(
            name = name,
            defaultWidth = 24.dp,
            defaultHeight = 24.dp,
            viewportWidth = 24f,
            viewportHeight = 24f,
        ).apply {
            for (d in paths) {
                addPath(
                    addPathNodes(d),
                    stroke = SolidColor(Color.White),
                    strokeLineWidth = strokeWidth,
                    strokeLineCap = StrokeCap.Round,
                    strokeLineJoin = StrokeJoin.Round,
                )
            }
        }.build()
}
