package io.github.lewin671.remoteagent.ui

import androidx.compose.foundation.layout.size
import androidx.compose.material3.Icon
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.addPathNodes
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/*
 * Every icon of the interface. They all come from Lucide (ISC, the text is
 * res/raw/isc_lucide.txt), one per meaning (docs/design-system.md §5);
 * nothing else draws an icon, and no font glyph stands in for one. The path
 * data is lucide-react's, so both clients draw the same shapes: a 24 grid,
 * a line of 1.8 with round caps and joins (design-system §5).
 */

/** A Lucide icon from the paths of its SVG; [filled] also fills them. */
private fun lucide(name: String, vararg paths: String, filled: Boolean = false, strokeWidth: Float = 1.8f): ImageVector {
    val b = ImageVector.Builder(name, 24.dp, 24.dp, 24f, 24f)
    for (d in paths) b.addPath(
        addPathNodes(d), fill = if (filled) SolidColor(Color.Black) else null, stroke = SolidColor(Color.Black),
        strokeLineWidth = strokeWidth, strokeLineCap = StrokeCap.Round, strokeLineJoin = StrokeJoin.Round,
    )
    return b.build()
}

/** An SVG circle as a path: two half turns. */
private fun circle(cx: Int, cy: Int, r: Int) = "M${cx - r} ${cy}a$r $r 0 1 0 ${2 * r} 0a$r $r 0 1 0 ${-2 * r} 0z"

object Lucide {
    val Clock = lucide("clock", circle(12, 12, 10), "M12 6v6l4 2")
    /** A scheduled task that runs more than once. */
    val Repeat = lucide("repeat", "m17 2 4 4-4 4", "M3 11v-1a4 4 0 0 1 4-4h14", "m7 22-4-4 4-4", "M21 13v1a4 4 0 0 1-4 4H3")

    /** Goes to another page or sheet. */
    val ChevronRight = lucide("chevron-right", "m9 18 6-6-6-6")

    /** Back to the previous page, or up one folder. */
    val ChevronLeft = lucide("chevron-left", "m15 18-6-6 6-6")

    /** Opens in place, or the menu right under it. */
    val ChevronDown = lucide("chevron-down", "m6 9 6 6 6-6")

    /** Closes what opened in place. */
    val ChevronUp = lucide("chevron-up", "m18 15-6-6-6 6")

    /** More actions. */
    val Ellipsis = lucide("ellipsis", circle(12, 12, 1), circle(19, 12, 1), circle(5, 12, 1))

    /** Adds to the message, or to the end of a list. */
    val Image = lucide("image", "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z", circle(9, 9, 2), "m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21")
    val File = lucide("file", "M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z", "M14 2v6h6")
    val Paperclip = lucide("paperclip", "m21.44 11.05-9.19 9.19a6 6 0 0 1-8.49-8.49l8.57-8.57A4 4 0 1 1 18 8.84l-8.59 8.57a2 2 0 0 1-2.83-2.83l8.49-8.48")
    val Plus = lucide("plus", "M5 12h14", "M12 5v14")

    /** Edits a pending message. */
    val Pencil = lucide(
        "pencil",
        "M21.174 6.812a1 1 0 0 0-3.986-3.987L3.842 16.174a2 2 0 0 0-.5.83l-1.321 4.352a.5.5 0 0 0 .623.622l4.353-1.32a2 2 0 0 0 .83-.497z",
        "m15 5 4 4",
    )

    /** A new session. */
    val SquarePen = lucide(
        "square-pen",
        "M12 3H5a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h14a2 2 0 0 0 2-2v-7",
        "M18.375 2.625a1 1 0 0 1 3 3l-9.013 9.014a2 2 0 0 1-.853.505l-2.873.84a.5.5 0 0 1-.62-.62l.84-2.873a2 2 0 0 1 .506-.852z",
    )

    /** Sends; the terminal's up key. */
    val ArrowUp = lucide("arrow-up", "m5 12 7-7 7 7", "M12 19V5")

    /** Copies a code block of a reply. Lucide's rect of 14 at 8,8 with corners of 2. */
    val Copy = lucide("copy", "M10 8h10a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H10a2 2 0 0 1-2-2V10a2 2 0 0 1 2-2z", "M4 16c-1.1 0-2-.9-2-2V4c0-1.1.9-2 2-2h10c1.1 0 2 .9 2 2")

    /** A task of a reply's task list, open and done: Lucide's square, not filled, and square-check. */
    val Box = lucide("square", "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z")
    val BoxChecked = lucide("square-check", "M5 3h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2z", "m9 12 2 2 4-4")

    /** Down to the newest message; the terminal's down key. */
    val ArrowDown = lucide("arrow-down", "M12 5v14", "m19 12-7 7-7-7")

    /** A push went out to you: the receipt in a conversation. */
    val Bell = lucide(
        "bell",
        "M10.268 21a2 2 0 0 0 3.464 0",
        "M3.262 15.326A1 1 0 0 0 4 17h16a1 1 0 0 0 .74-1.673C19.41 13.956 18 12.499 18 8A6 6 0 0 0 6 8c0 4.499-1.411 5.956-2.738 7.326",
    )

    /** Done; also the chosen one of several. */
    val Check = lucide("check", "M20 6 9 17l-5-5")

    /** Failed; also closes and clears. */
    val X = lucide("x", "M18 6 6 18", "m6 6 12 12")

    /** Cancelled or interrupted, at the head of a tool line. */
    val Minus = lucide("minus", "M5 12h14")

    /** In progress; [Mark] turns it. */
    val LoaderCircle = lucide("loader-circle", "M21 12a9 9 0 1 1-6.219-8.56")

    /** Not over, and nothing here follows it: a command left in the background. */
    val CircleDashed = lucide(
        "circle-dashed", "M10.1 2.182a10 10 0 0 1 3.8 0", "M13.9 21.818a10 10 0 0 1-3.8 0", "M17.609 3.721a10 10 0 0 1 2.69 2.7",
        "M2.182 13.9a10 10 0 0 1 0-3.8", "M20.279 17.609a10 10 0 0 1-2.7 2.69", "M21.818 10.1a10 10 0 0 1 0 3.8",
        "M3.721 6.391a10 10 0 0 1 2.7-2.69", "M6.391 20.279a10 10 0 0 1-2.69-2.7",
    )

    /** Filters a list. */
    val Search = lucide("search", "m21 21-4.34-4.34", circle(11, 11, 8))

    /** The sessions tab. */
    val MessageCircle = lucide("message-circle", "M7.9 20A9 9 0 1 0 4 16.1L2 22Z")

    /** Settings: the home's gear. */
    val Settings = lucide(
        "settings",
        "M9.671 4.136a2.34 2.34 0 0 1 4.659 0 2.34 2.34 0 0 0 3.319 1.915 2.34 2.34 0 0 1 2.33 4.033 2.34 2.34 0 0 0 0 3.831 2.34 2.34 0 0 1-2.33 4.033 2.34 2.34 0 0 0-3.319 1.915 2.34 2.34 0 0 1-4.659 0 2.34 2.34 0 0 0-3.32-1.915 2.34 2.34 0 0 1-2.33-4.033 2.34 2.34 0 0 0 0-3.831A2.34 2.34 0 0 1 6.35 6.051a2.34 2.34 0 0 0 3.319-1.915",
        circle(12, 12, 3),
    )

    /** No network on this device, and a server out of reach. */
    val WifiOff = lucide(
        "wifi-off",
        "M12 20h.01", "M8.5 16.429a5 5 0 0 1 7 0", "M5 12.859a10 10 0 0 1 5.17-2.69", "M19 12.859a10 10 0 0 0-2.007-1.523",
        "M2 8.82a15 15 0 0 1 4.177-2.643", "M22 8.82a15 15 0 0 0-11.288-3.764", "m2 2 20 20",
    )
    val CloudOff = lucide(
        "cloud-off",
        "m2 2 20 20", "M5.782 5.782A7 7 0 0 0 9 19h8.5a4.5 4.5 0 0 0 1.307-.193", "M21.532 16.5A4.5 4.5 0 0 0 17.5 10h-1.79A7.008 7.008 0 0 0 10 5.07",
    )

    /** A computer. */
    val Laptop = lucide(
        "laptop",
        "M18 5a2 2 0 0 1 2 2v8.526a2 2 0 0 0 .212.897l1.068 2.127a1 1 0 0 1-.9 1.45H3.62a1 1 0 0 1-.9-1.45l1.068-2.127A2 2 0 0 0 4 15.526V7a2 2 0 0 1 2-2z",
        "M20.054 15.987H3.946",
    )

    /** 电脑状态 (界面稿 v2 的线形图标): the processor, the memory, the disk and a process (the terminal). */
    val Cpu = lucide(
        "cpu",
        "M8.5 6h7A2.5 2.5 0 0 1 18 8.5v7a2.5 2.5 0 0 1-2.5 2.5h-7A2.5 2.5 0 0 1 6 15.5v-7A2.5 2.5 0 0 1 8.5 6z",
        "M9.5 3v3", "M14.5 3v3", "M9.5 18v3", "M14.5 18v3", "M3 9.5h3", "M3 14.5h3", "M18 9.5h3", "M18 14.5h3",
    )
    val Memory = lucide(
        "memory",
        "M5 7h14a2 2 0 0 1 2 2v5a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2z",
        "M7 10.5v2", "M11 10.5v2", "M15 10.5v2", "M6 16v2.5", "M12 16v2.5", "M18 16v2.5",
    )
    val HardDrive = lucide("hard-drive", "M3.5 14.5 6 6a2 2 0 0 1 1.9-1.5h8.2A2 2 0 0 1 18 6l2.5 8.5v3a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2zM3.5 14.5h17M7.5 17h.01")
    val Terminal = lucide("terminal", "M6 4.5h12a3 3 0 0 1 3 3v9a3 3 0 0 1-3 3H6a3 3 0 0 1-3-3v-9a3 3 0 0 1 3-3z", "m7.5 10 3 2.5-3 2.5", "M13 15h3.5")

    /** Client devices: Lucide globe, smartphone and tablet. */
    val Globe = lucide("globe", circle(12, 12, 10), "M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20", "M2 12h20")
    val Smartphone = lucide("smartphone", "M7 2h10a2 2 0 0 1 2 2v16a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2z", "M12 18h.01")
    val Tablet = lucide("tablet", "M6 2h12a2 2 0 0 1 2 2v16a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2z", "M12 18h.01")

    /** The terminal's remaining arrow keys and its return key. */
    val ArrowLeft = lucide("arrow-left", "m12 19-7-7 7-7", "M19 12H5")
    val ArrowRight = lucide("arrow-right", "M5 12h14", "m12 5 7 7-7 7")
    val CornerDownLeft = lucide("corner-down-left", "M20 4v7a4 4 0 0 1-4 4H4", "m9 10-5 5 5 5")

    /** Shows or hides the phone's keyboard under the terminal. Lucide's rect of 20 by 16 at 2,4 with corners of 2. */
    val Keyboard = lucide(
        "keyboard",
        "M10 8h.01", "M12 12h.01", "M14 8h.01", "M16 12h.01", "M18 8h.01", "M6 8h.01", "M7 16h10", "M8 12h.01",
        "M4 4h16a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2z",
    )

    /** Fits the terminal to this screen. */
    val Maximize2 = lucide("maximize-2", "M15 3h6v6", "m21 3-7 7", "m3 21 7-7", "M9 21H3v-6")

    /** Direct LAN/P2P connection indicator. */
    val Zap = lucide("zap", "M4 14a1 1 0 0 1-.78-1.63l9.9-10.2a.5.5 0 0 1 .86.46l-1.92 6.02A1 1 0 0 0 13 10h7a1 1 0 0 1 .78 1.63l-9.9 10.2a.5.5 0 0 1-.86-.46l1.92-6.02A1 1 0 0 0 11 14z")

    /** Speedometer / gauge icon for usage & speed entry. */
    val Gauge = lucide("gauge", "m12 14 4-4", "M3.34 19a10 10 0 1 1 17.32 0")

    /** Attention / warning alert icon with circle. */
    val CircleAlert = lucide("circle-alert", circle(12, 12, 10), "M12 8v4", "M12 16h.01")

    /** Bare exclamation mark inside a 28dp orange `wait` circle (13dp visual height, 2.4 stroke, centered when drawn at 24dp). */
    val Exclamation = lucide("exclamation", "M12 6.7v5.8", "M12 17.29v.02", strokeWidth = 2.4f)

    /** Fork session action in context menus. */
    val GitFork = lucide("git-fork", circle(12, 18, 3), circle(6, 6, 3), circle(18, 6, 3), "M18 9v2c0 .6-.4 1-1 1H7c-.6 0-1-.4-1-1V9", "M12 12v3")

    /** Run now / resume action in schedule context menus. */
    val Play = lucide("play", "M5 5a2 2 0 0 1 3.008-1.728l11.997 6.998a2 2 0 0 1 .003 3.458l-12 7A2 2 0 0 1 5 19z")

    /** Pause action in schedule context menus. */
    val Pause = lucide("pause", "M15 4h3a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1h-3a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1z", "M6 4h3a1 1 0 0 1 1 1v14a1 1 0 0 1-1 1H6a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1z")

    /** Destructive end/delete action in context menus. */
    val Trash2 = lucide("trash-2", "M3 6h18", "M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2m3 0v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6", "M10 11v6", "M14 11v6")
}

/**
 * An icon in the color of the text it is with. One that is a button by
 * itself is 20 to 22 dp, 22 in a glass button and the tabs, and says what it does in
 * [contentDescription] unless its tap target already does; one beside its
 * words is decoration and leaves it null.
 */
@Composable
fun Ic(icon: ImageVector, size: Dp, tint: Color, modifier: Modifier = Modifier, contentDescription: String? = null) {
    Icon(icon, contentDescription, modifier.size(size), tint)
}

/** The size of an icon in a line of text: as tall as [style]'s letters. */
@Composable
fun iconSize(style: TextStyle): Dp = with(LocalDensity.current) { style.fontSize.toDp() }
