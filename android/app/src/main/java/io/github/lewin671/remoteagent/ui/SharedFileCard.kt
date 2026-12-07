package io.github.lewin671.remoteagent.ui

import android.widget.Toast
import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.scaleIn
import androidx.compose.animation.scaleOut
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Icon
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.produceState
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Rect
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.LayoutCoordinates
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionOnScreen
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextMeasurer
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.unit.toSize
import io.github.lewin671.remoteagent.RaApp
import io.github.lewin671.remoteagent.core.proto.SessionSharedFileItem
import io.github.lewin671.remoteagent.core.proto.SharedFileCardStatus
import io.github.lewin671.remoteagent.core.proto.SharedFileKind
import io.github.lewin671.remoteagent.core.proto.SharedFilePrimaryAction
import java.io.File
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

private val SharedSubtitleStyle = T.s13.copy(fontFeatureSettings = "tnum")

/** In-chat container rendering one or more Agent-shared file cards stacked with 8dp gaps. */
@Composable
internal fun SharedFilesBlock(
    files: List<SessionSharedFileItem>,
    sessionId: String,
    modifier: Modifier = Modifier,
) {
    val context = LocalContext.current
    val host = LocalSharedFileHost.current
    val manager = host?.manager ?: RaApp.instance.sharedFiles
    val scope = rememberCoroutineScope()

    Column(
        modifier = modifier.fillMaxWidth().padding(horizontal = ChatSide, vertical = 4.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        for (item in files) {
            val localFile by produceState<File?>(null, sessionId, item.fileId, item.displayName, item.status) {
                value = if (item.status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_DOWNLOADED) {
                    withContext(manager.ioDispatcher) {
                        manager.localFileIfDownloaded(sessionId, item.fileId, item.displayName)
                    }.also { found ->
                        if (found == null) manager.reportLocalMissing(sessionId, item.fileId)
                    }
                } else {
                    null
                }
            }
            val thumbPx = with(LocalDensity.current) { SharedTileSize.roundToPx() }
            val thumb by produceState<ImageBitmap?>(null, localFile?.absolutePath, item.status, item.kind) {
                val file = localFile
                value = if (item.status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_DOWNLOADED && file != null) {
                    val bmp = manager.loadThumbnail(file, item.kind, thumbPx)
                    if (bmp == null && withContext(manager.ioDispatcher) { !file.isFile }) {
                        manager.reportLocalMissing(sessionId, item.fileId)
                    }
                    bmp
                } else {
                    null
                }
            }

            var cardCoords by remember { mutableStateOf<LayoutCoordinates?>(null) }
            val token = remember { Any() }
            // The pressed card is drawn lifted in the overlay: never show it twice.
            val hiddenBehindOverlay = host?.menuTarget?.token === token
            val disabledReason = if (item.hasPrimaryDisabledReason()) uiText(item.primaryDisabledReason) else ""

            val handlePrimaryClick: () -> Unit = {
                if (!item.primaryEnabled) {
                    if (disabledReason.isNotEmpty()) {
                        Toast.makeText(context, disabledReason, Toast.LENGTH_SHORT).show()
                    }
                } else {
                    when (item.primaryAction) {
                        SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_DOWNLOAD,
                        SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_RESUME,
                        SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_RETRY ->
                            if (host != null) host.startDownload(item)
                            else manager.startDownload(sessionId, item.fileId, autoOpenIfStaying = true)
                        SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_PAUSE -> manager.pause(sessionId, item.fileId)
                        SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_OPEN -> {
                            scope.launch {
                                val local = withContext(manager.ioDispatcher) {
                                    localFile?.takeIf { it.isFile }
                                        ?: manager.localFileIfDownloaded(sessionId, item.fileId, item.displayName)
                                }
                                if (local != null) {
                                    openSharedFile(context, item, local, host)
                                } else {
                                    manager.reportLocalMissing(sessionId, item.fileId)
                                }
                            }
                        }
                        else -> Unit
                    }
                }
            }

            SharedFileCard(
                item = item,
                thumbnail = thumb,
                lifted = false,
                onClick = handlePrimaryClick,
                onButtonClick = handlePrimaryClick,
                onLongClick = {
                    val coords = cardCoords
                    if (item.hasContextMenu() && host != null && coords != null && coords.isAttached) {
                        host.menuTarget = SharedFileMenuRequest(
                            item = item,
                            cardBoundsOnScreen = Rect(coords.positionOnScreen(), coords.size.toSize()),
                            thumbnail = thumb,
                            token = token,
                        )
                    }
                },
                modifier = Modifier
                    .onGloballyPositioned { cardCoords = it }
                    .testTag(SharedFileCardTag)
                    .graphicsLayer { alpha = if (hiddenBehindOverlay) 0f else 1f },
            )
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
internal fun SharedFileCard(
    item: SessionSharedFileItem,
    thumbnail: ImageBitmap?,
    lifted: Boolean,
    onClick: () -> Unit,
    onButtonClick: () -> Unit,
    onLongClick: () -> Unit,
    modifier: Modifier = Modifier,
    shadowAlpha: Float = 1f,
) {
    val p = pal
    val displayName = item.displayName
    val cardDesc = if (item.hasA11YLabel()) uiText(item.a11YLabel) else displayName

    val bg = if (lifted) SharedFileSpec.liftSurface(p.dark) else p.bubble
    val hairlineColor = SharedFileSpec.darkHairline(p.dark)
    val floatShadowMod =
        if (lifted) {
            Modifier
                .sharedFloatingShadow(SharedFileSpec.CardRadius, p.dark, shadowAlpha)
                .then(
                    if (hairlineColor != null) {
                        Modifier.border(
                            width = 0.5.dp,
                            color = hairlineColor.copy(alpha = hairlineColor.alpha * shadowAlpha),
                            shape = RoundedCornerShape(SharedFileSpec.CardRadius),
                        )
                    } else {
                        Modifier
                    },
                )
        } else {
            Modifier
        }

    Row(
        modifier = modifier
            .widthIn(max = SharedFileSpec.CardWidth)
            .fillMaxWidth()
            .then(floatShadowMod)
            .clip(RoundedCornerShape(SharedFileSpec.CardRadius))
            .background(bg)
            .combinedClickable(
                onClick = onClick,
                onLongClick = onLongClick,
            )
            .semantics(mergeDescendants = false) {
                contentDescription = cardDesc
                role = Role.Button
            }
            .padding(PaddingValues(start = 10.dp, top = 10.dp, end = 12.dp, bottom = 10.dp)),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        SharedFileTile(
            kind = item.kind,
            status = item.status,
            thumbnail = thumbnail,
        )

        Column(modifier = Modifier.weight(1f)) {
            MiddleEllipsizedFileName(
                name = displayName,
                head = item.nameHead,
                tail = item.nameTail,
                color = when (item.status) {
                    SharedFileCardStatus.SHARED_FILE_CARD_STATUS_OFFLINE -> p.ink2
                    SharedFileCardStatus.SHARED_FILE_CARD_STATUS_CLEANED -> p.ink3
                    else -> p.ink
                },
            )
            Spacer(Modifier.height(2.dp))
            val subtitleText = if (item.hasSubtitle()) uiText(item.subtitle) else ""
            val subtitleColor = when {
                item.subtitleIsError -> p.red
                item.status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_CLEANED -> p.ink3
                else -> p.ink2
            }
            // Never an ellipsis: a long line wraps to a second one and the card grows.
            Text(
                text = subtitleText,
                style = SharedSubtitleStyle,
                color = subtitleColor,
                maxLines = 2,
                overflow = TextOverflow.Clip,
            )
        }

        if (item.primaryAction != SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_UNSPECIFIED) {
            SharedFileTrailingControl(
                item = item,
                onClick = onButtonClick,
            )
        }
    }
}

/** The audio tile of the card at the size the player shows it: same gradient and note, scaled. */
@Composable
internal fun SharedFileAudioArtwork(modifier: Modifier = Modifier) {
    SharedFileTile(
        kind = SharedFileKind.SHARED_FILE_KIND_AUDIO,
        status = SharedFileCardStatus.SHARED_FILE_CARD_STATUS_DOWNLOADED,
        thumbnail = null,
        size = 96.dp,
        radius = 24.dp,
        modifier = modifier,
    )
}

@Composable
private fun SharedFileTile(
    kind: SharedFileKind,
    status: SharedFileCardStatus,
    thumbnail: ImageBitmap?,
    size: Dp = SharedFileSpec.TileSize,
    radius: Dp = SharedFileSpec.TileRadius,
    modifier: Modifier = Modifier,
) {
    val muted = status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_OFFLINE ||
        status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_CLEANED
    val (rawStart, rawEnd) = when (kind) {
        SharedFileKind.SHARED_FILE_KIND_VIDEO -> Color(0xFF7D7AFF) to Color(0xFF5856D6)
        SharedFileKind.SHARED_FILE_KIND_IMAGE -> Color(0xFF5AC8FA) to Color(0xFF2F9BF0)
        SharedFileKind.SHARED_FILE_KIND_AUDIO -> Color(0xFFFFB45E) to Color(0xFFFF9500)
        SharedFileKind.SHARED_FILE_KIND_PDF,
        SharedFileKind.SHARED_FILE_KIND_DOC -> Color(0xFFFF8A80) to Color(0xFFFF453A)
        else -> Color(0xFFB0B0B8) to Color(0xFF8E8E93)
    }
    val startColor = if (muted) toGrayscale(rawStart) else rawStart
    val endColor = if (muted) toGrayscale(rawEnd) else rawEnd

    val showThumb = status == SharedFileCardStatus.SHARED_FILE_CARD_STATUS_DOWNLOADED && thumbnail != null
    val thumbAlpha by animateFloatAsState(
        targetValue = if (showThumb) 1f else 0f,
        animationSpec = tween(Motion.BASE),
    )

    Box(
        modifier = modifier
            .size(size)
            .clip(RoundedCornerShape(radius))
            .alpha(if (muted) 0.55f else 1f)
            .drawBehind {
                drawRect(
                    Brush.linearGradient(
                        colors = listOf(startColor, endColor),
                        start = Offset(0.33f * this.size.width, 0f),
                        end = Offset(0.67f * this.size.width, this.size.height),
                    ),
                )
            },
        contentAlignment = Alignment.Center,
    ) {
        Icon(
            imageVector = when (kind) {
                SharedFileKind.SHARED_FILE_KIND_VIDEO -> SharedFileIcons.Video
                SharedFileKind.SHARED_FILE_KIND_IMAGE -> SharedFileIcons.Image
                SharedFileKind.SHARED_FILE_KIND_AUDIO -> SharedFileIcons.Audio
                SharedFileKind.SHARED_FILE_KIND_ARCHIVE -> SharedFileIcons.Zip
                else -> SharedFileIcons.Doc
            },
            contentDescription = null,
            tint = Color.White,
            modifier = Modifier.size(size * (22f / 44f)),
        )

        if (thumbnail != null && thumbAlpha > 0f) {
            Image(
                bitmap = thumbnail,
                contentDescription = null,
                contentScale = ContentScale.Crop,
                modifier = Modifier.fillMaxSize().alpha(thumbAlpha),
            )
            if (kind == SharedFileKind.SHARED_FILE_KIND_VIDEO) {
                Canvas(Modifier.fillMaxSize().alpha(thumbAlpha)) {
                    drawRect(
                        brush = Brush.radialGradient(
                            colors = listOf(Color.Black.copy(alpha = 0.28f), Color.Transparent),
                            center = center,
                            radius = this.size.minDimension * 0.60f,
                        ),
                    )
                }
                Icon(
                    imageVector = SharedFileIcons.PlayFilled,
                    contentDescription = null,
                    tint = Color.White,
                    modifier = Modifier.size(16.dp).alpha(thumbAlpha),
                )
            }
        }
    }
}

private fun toGrayscale(color: Color): Color {
    val l = (0.299f * color.red + 0.587f * color.green + 0.114f * color.blue).coerceIn(0f, 1f)
    return Color(red = l, green = l, blue = l, alpha = color.alpha)
}

/** Large system fonts give the name a second line: one line up to this scale. */
internal const val SharedFileNameOneLineMaxFontScale = 1.15f

internal fun sharedFileNameMaxLines(fontScale: Float): Int =
    if (fontScale <= SharedFileNameOneLineMaxFontScale) 1 else 2

@Composable
internal fun MiddleEllipsizedFileName(
    name: String,
    head: String,
    tail: String,
    color: Color,
    modifier: Modifier = Modifier.fillMaxWidth(),
    style: TextStyle = T.s15b.copy(lineHeight = 20.sp, letterSpacing = (-0.1).sp),
    maxLines: Int = sharedFileNameMaxLines(LocalDensity.current.fontScale),
    overflow: TextOverflow = TextOverflow.Ellipsis,
    contentAlignment: Alignment = Alignment.TopStart,
    contentDescription: String? = null,
) {
    val textMeasurer = rememberTextMeasurer()
    BoxWithConstraints(modifier = modifier, contentAlignment = contentAlignment) {
        val maxWidthPx = constraints.maxWidth
        val display = remember(name, head, tail, style, maxWidthPx, maxLines) {
            fitMiddleEllipsizedName(name, head, tail, style, maxWidthPx, maxLines, textMeasurer)
        }
        Text(
            text = display,
            style = style,
            color = color,
            maxLines = maxLines,
            softWrap = maxLines > 1,
            overflow = overflow,
            modifier = if (contentDescription != null) Modifier.semantics { this.contentDescription = contentDescription } else Modifier,
        )
    }
}

/** Fits Core's pre-split `(head, tail)` into [maxWidthPx] on [maxLines] using Compose's [TextMeasurer]. */
internal fun fitMiddleEllipsizedName(
    name: String,
    head: String,
    tail: String,
    style: TextStyle,
    maxWidthPx: Int,
    maxLines: Int,
    textMeasurer: TextMeasurer,
): String {
    if (name.isEmpty() || maxWidthPx <= 0) return name

    fun fits(text: String): Boolean {
        val m = textMeasurer.measure(
            text = text,
            style = style,
            maxLines = maxLines,
            softWrap = maxLines > 1,
            constraints = if (maxLines > 1) Constraints(maxWidth = maxWidthPx) else Constraints(),
        )
        return !m.hasVisualOverflow && m.size.width <= maxWidthPx
    }

    if (fits(name)) return name
    if (tail.isEmpty() || head.isEmpty()) return name

    var lo = 0
    var hi = head.length
    var best = "…$tail"
    while (lo <= hi) {
        val midpoint = (lo + hi) ushr 1
        var mid = midpoint
        if (mid > 0 && mid < head.length && Character.isHighSurrogate(head[mid - 1])) {
            mid--
        }
        val candidate = "${head.substring(0, mid)}…$tail"
        if (fits(candidate)) {
            best = candidate
            lo = midpoint + 1
        } else {
            hi = midpoint - 1
        }
    }
    return best
}

@Composable
private fun SharedFileTrailingControl(
    item: SessionSharedFileItem,
    onClick: () -> Unit,
) {
    val p = pal
    val fill2 = SharedFileSpec.controlFill(p.dark)
    val blue = p.blue
    val buttonDesc = if (item.hasPrimaryLabel()) uiText(item.primaryLabel) else ""

    AnimatedContent(
        targetState = item.primaryAction,
        transitionSpec = {
            (fadeIn(tween(Motion.BASE)) + scaleIn(tween(Motion.BASE), initialScale = 0.9f)) togetherWith
                (fadeOut(tween(Motion.FAST)) + scaleOut(tween(Motion.FAST), targetScale = 0.9f))
        },
        contentAlignment = Alignment.Center,
    ) { action ->
        when (action) {
            SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_DOWNLOAD -> {
                val iconTint = if (!item.primaryEnabled) p.ink3 else blue
                TouchTargetBox(
                    visualWidth = 30.dp,
                    description = buttonDesc,
                    onClick = onClick,
                ) {
                    Box(
                        modifier = Modifier.size(30.dp).clip(CircleShape).background(fill2),
                        contentAlignment = Alignment.Center,
                    ) {
                        Icon(
                            imageVector = SharedFileIcons.Down,
                            contentDescription = null,
                            tint = iconTint,
                            modifier = Modifier.size(15.dp),
                        )
                    }
                }
            }
            SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_PAUSE,
            SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_RESUME -> {
                val targetFraction = if (item.sizeBytes > 0L) {
                    item.progress.toFloat().coerceIn(0.03f, 1f)
                } else 0.05f
                val animFraction by animateFloatAsState(
                    targetValue = targetFraction,
                    animationSpec = tween(180, easing = LinearEasing),
                )
                val ringColor = if (item.primaryEnabled) blue else p.ink3
                TouchTargetBox(
                    visualWidth = 30.dp,
                    description = buttonDesc,
                    onClick = onClick,
                ) {
                    Box(modifier = Modifier.size(30.dp), contentAlignment = Alignment.Center) {
                        Canvas(Modifier.fillMaxSize()) {
                            val strokePx = 2.6.dp.toPx()
                            val inset = 2.dp.toPx()
                            val arcSize = androidx.compose.ui.geometry.Size(
                                size.width - inset * 2,
                                size.height - inset * 2,
                            )
                            val tl = Offset(inset, inset)
                            drawArc(
                                color = fill2,
                                startAngle = 0f,
                                sweepAngle = 360f,
                                useCenter = false,
                                topLeft = tl,
                                size = arcSize,
                                style = Stroke(width = strokePx),
                            )
                            drawArc(
                                color = ringColor,
                                startAngle = -90f,
                                sweepAngle = 360f * animFraction,
                                useCenter = false,
                                topLeft = tl,
                                size = arcSize,
                                style = Stroke(width = strokePx, cap = StrokeCap.Round),
                            )
                        }
                        if (action == SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_PAUSE) {
                            Box(
                                modifier = Modifier
                                    .size(9.dp)
                                    .clip(RoundedCornerShape(2.5.dp))
                                    .background(ringColor),
                            )
                        } else {
                            Icon(
                                imageVector = SharedFileIcons.Down,
                                contentDescription = null,
                                tint = ringColor,
                                modifier = Modifier.size(13.dp),
                            )
                        }
                    }
                }
            }
            SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_OPEN,
            SharedFilePrimaryAction.SHARED_FILE_PRIMARY_ACTION_RETRY -> {
                Box(
                    modifier = Modifier
                        .height(30.dp)
                        .clip(RoundedCornerShape(SharedFileSpec.PillRadius))
                        .background(fill2)
                        .clickable(onClick = onClick)
                        .semantics {
                            contentDescription = buttonDesc
                            role = Role.Button
                        }
                        .padding(horizontal = 14.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    Text(
                        text = buttonDesc,
                        style = T.s15b.copy(lineHeight = 20.sp),
                        color = blue,
                        maxLines = 1,
                    )
                }
            }
            else -> Unit
        }
    }
}

/**
 * Preserves the exact visual width of a 30dp trailing circle while guaranteeing a >= 44dp vertical
 * and horizontal accessibility hit area within the card.
 */
@Composable
private fun TouchTargetBox(
    visualWidth: Dp,
    description: String,
    onClick: () -> Unit,
    content: @Composable () -> Unit,
) {
    Box(
        modifier = Modifier
            .size(visualWidth, 44.dp)
            .clickable(
                interactionSource = remember { MutableInteractionSource() },
                indication = null,
                onClick = onClick,
            )
            .semantics {
                contentDescription = description
                role = Role.Button
            },
        contentAlignment = Alignment.Center,
    ) {
        content()
    }
}
