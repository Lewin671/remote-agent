package screens

import (
	"strconv"
	"strings"

	"github.com/Lewin671/remote-agent/clientcore/domain/attachments"
	"github.com/Lewin671/remote-agent/clientcore/domain/sharedfiles"
	"github.com/Lewin671/remote-agent/clientcore/text"
	corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"
)

// AttachmentDraftItemSnapshot is a read-only projection input describing one draft item.
type AttachmentDraftItemSnapshot struct {
	ID           string
	Kind         corev1.AttachmentItemKind
	IsVideo      bool
	State        corev1.AttachmentItemState
	Progress     float64
	ProgressPct  int32
	DisplayName  string
	FileName     string
	SizeBytes    int64
	HasDuration  bool
	DurationMs   int64
	SourceRef    string
	PreparedRef  string
	ThumbRef     string
	RemoteOnly   bool
	HasLocalCopy bool
	ReadyForSend bool
	Problem      *corev1.ImageProblemView
	FileError    *corev1.Text
}

// AttachmentDraftSnapshot is a read-only projection input supplied by app to screens.
type AttachmentDraftSnapshot struct {
	Scope                 *corev1.DraftScope
	Text                  string
	TextRevision          uint64
	Restoring             bool
	Sending               bool
	Original              bool
	CanToggleOriginal     bool
	ReservedImages        int32
	ReservedFiles         int32
	SessionExited         bool
	OnlineReady           bool
	Caps                  attachments.ResolvedCaps
	Items                 []AttachmentDraftItemSnapshot
	ViewerOpen            bool
	ViewerIndex           int32
	Notice                *corev1.Text
	StorageError          *corev1.Text
	StorageErrorRetryable bool
}

// AttachmentDraftView resolves and builds the AttachmentDraftView for scope from State.
func (st *State) AttachmentDraftView(scope *corev1.DraftScope) *corev1.AttachmentDraftView {
	if st == nil || st.DraftSnapshotFn == nil || scope == nil {
		return nil
	}
	return BuildAttachmentDraftView(st.DraftSnapshotFn(scope))
}

func cloneDraftScopeView(s *corev1.DraftScope) *corev1.DraftScope {
	if s == nil {
		return nil
	}
	return &corev1.DraftScope{Kind: s.Kind, Id: s.Id}
}

// BuildAttachmentDraftView constructs an AttachmentDraftView purely from snap.
func BuildAttachmentDraftView(snap *AttachmentDraftSnapshot) *corev1.AttachmentDraftView {
	if snap == nil {
		return nil
	}

	var curImgs, curFiles int32
	for i := range snap.Items {
		if snap.Items[i].Kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE {
			curImgs++
		} else {
			curFiles++
		}
	}
	effImgs := curImgs + snap.ReservedImages
	effFiles := curFiles + snap.ReservedFiles
	caps := snap.Caps

	imagesAllowed := caps.SupportsImages && caps.ImageUploadBlockedReason == nil
	filesAllowed := caps.SupportsFiles && caps.FileUploadBlockedReason == nil
	room := attachments.LibraryRoom(effImgs, caps.MaxImages, effFiles, caps.MaxFiles, imagesAllowed, filesAllowed)

	var galleryBlocked *corev1.Text
	if !imagesAllowed && !filesAllowed {
		if caps.ImageUploadBlockedReason != nil {
			galleryBlocked = caps.ImageUploadBlockedReason
		} else {
			galleryBlocked = caps.FileUploadBlockedReason
		}
	} else if room == 0 {
		if imagesAllowed {
			galleryBlocked = text.Msg(text.KeyAttachmentMaxImages, text.Int("count", int64(caps.MaxImages)))
		} else {
			galleryBlocked = text.Msg(text.KeyAttachmentMaxFiles, text.Int("count", int64(caps.MaxFiles)))
		}
	}

	restoring := snap.Restoring
	hasPendingPicks := snap.ReservedImages > 0 || snap.ReservedFiles > 0
	canPickImages := !restoring && imagesAllowed && effImgs < caps.MaxImages
	canPickFiles := !restoring && filesAllowed && effFiles < caps.MaxFiles
	canPickGallery := !restoring && (imagesAllowed || filesAllowed) && room > 0
	canAttach := !restoring && (canPickGallery || canPickFiles)

	var imagesPickBlocked, filesPickBlocked *corev1.Text
	if !canPickImages && !restoring {
		if caps.ImageUploadBlockedReason != nil {
			imagesPickBlocked = caps.ImageUploadBlockedReason
		} else if caps.SupportsImages {
			imagesPickBlocked = text.Msg(text.KeyAttachmentMaxImages, text.Int("count", int64(caps.MaxImages)))
		}
	}
	if !canPickFiles && !restoring {
		if caps.FileUploadBlockedReason != nil {
			filesPickBlocked = caps.FileUploadBlockedReason
		} else if caps.SupportsFiles {
			filesPickBlocked = text.Msg(text.KeyAttachmentMaxFiles, text.Int("count", int64(caps.MaxFiles)))
		}
	}
	var attachBlocked *corev1.Text
	if !canAttach && !restoring {
		switch {
		case galleryBlocked != nil:
			attachBlocked = galleryBlocked
		case filesPickBlocked != nil:
			attachBlocked = filesPickBlocked
		case imagesPickBlocked != nil:
			attachBlocked = imagesPickBlocked
		}
	}

	var (
		allViews        []*corev1.AttachmentDraftItemView
		imgViews        []*corev1.AttachmentDraftItemView
		thumbViews      []*corev1.AttachmentDraftItemView
		fileChipViews   []*corev1.AttachmentDraftItemView
		imgProblems     []*corev1.ImageProblemView
		totalImageBytes int64
		anyBusy         bool
		allReady        = !restoring && !snap.Sending && !hasPendingPicks
		firstFileErr    *corev1.Text
		firstVideoErr   *corev1.Text
		hasFiles        bool
		imgIdx          int32
	)
	for i := range snap.Items {
		it := &snap.Items[i]
		isImg := it.Kind == corev1.AttachmentItemKind_ATTACHMENT_ITEM_KIND_IMAGE
		if !isImg {
			hasFiles = true
		}
		effState := it.State
		if effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY && !it.ReadyForSend {
			allReady = false
		}
		switch effState {
		case corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PREPARING,
			corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_UPLOADING,
			corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_WAITING_RECONNECT:
			anyBusy = true
			allReady = false
		case corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PAUSED,
			corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_FAILED:
			allReady = false
		}

		if isImg && it.SizeBytes > 0 {
			totalImageBytes += it.SizeBytes
		}
		if isImg && effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_FAILED && it.Problem != nil {
			imgProblems = append(imgProblems, it.Problem)
		}

		dispName := it.DisplayName
		if dispName == "" && it.FileName != "" {
			dispName = sharedfiles.SanitizeFileName(it.FileName)
		}
		head, tail := sharedfiles.SplitMiddleTruncateName(dispName)
		var sizeText *corev1.Text
		if it.SizeBytes >= 0 && (it.SizeBytes > 0 || !isImg) {
			sizeText = text.Plain(sharedfiles.FormatFileSize(it.SizeBytes))
		}
		var durText string
		if it.IsVideo && it.HasDuration && it.DurationMs > 0 {
			durText = sharedfiles.FormatMediaDuration(it.DurationMs)
		}

		itemImgIdx := int32(-1)
		var posText, posA11y, remA11y *corev1.Text
		if isImg {
			itemImgIdx = imgIdx
			posText = attachments.DraftViewerPositionText(imgIdx, curImgs)
			posA11y = text.Msg(text.KeyImagePosition, text.Int("index", int64(imgIdx+1)), text.Int("count", int64(curImgs)))
			remA11y = text.Msg(text.KeyImageRemoveIndex, text.Int("index", int64(imgIdx+1)))
			imgIdx++
		} else if it.IsVideo {
			remA11y = text.Msg(text.KeyAttachmentRemoveVideo, text.Str("name", dispName))
		} else {
			remA11y = text.Msg(text.KeyAttachmentRemoveFile, text.Str("name", dispName))
		}

		canRetry := effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_FAILED &&
			!it.RemoteOnly && it.HasLocalCopy &&
			(!isImg || it.Problem == nil || it.Problem.Retryable)
		canPause := effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_UPLOADING ||
			effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_WAITING_RECONNECT
		canResume := effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PAUSED && snap.OnlineReady
		var statusText, errCaption *corev1.Text
		if effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_FAILED {
			errCaption = attachments.DraftItemStatusText(it.Kind, effState, it.ProgressPct, it.Problem, it.FileError)
			if !isImg {
				if firstFileErr == nil {
					firstFileErr = errCaption
				}
				if it.IsVideo && firstVideoErr == nil {
					firstVideoErr = errCaption
				}
			}
		} else {
			statusText = attachments.DraftItemStatusText(it.Kind, effState, it.ProgressPct, it.Problem, it.FileError)
		}
		showProgress := (effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_UPLOADING ||
			effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_WAITING_RECONNECT ||
			effState == corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_PAUSED) &&
			(!isImg || snap.Original || (it.Progress > 0 && it.Progress < 1))
		var metaParts []*corev1.Text
		if sizeText != nil {
			metaParts = append(metaParts, sizeText)
		}
		if durText != "" {
			metaParts = append(metaParts, text.Plain(durText))
		}
		if statusText != nil && effState != corev1.AttachmentItemState_ATTACHMENT_ITEM_STATE_READY {
			metaParts = append(metaParts, statusText)
		}

		iv := &corev1.AttachmentDraftItemView{
			ItemId:       it.ID,
			Kind:         it.Kind,
			IsVideo:      it.IsVideo,
			State:        effState,
			Progress:     it.Progress,
			DisplayName:  dispName,
			NameHead:     head,
			NameTail:     tail,
			DurationText: durText,
			SourceRef:    it.SourceRef,
			PreparedRef:  it.PreparedRef,
			ThumbRef:     it.ThumbRef,
			StatusText:   statusText,
			Problem:      it.Problem,
			CanRetry:     canRetry,
			CanPause:     canPause,
			CanResume:    canResume,
			CanRemove:    !snap.Sending,
			ImageIndex:   itemImgIdx,
			PositionText: posText,
			PositionA11Y: posA11y,
			RemoveA11Y:   remA11y,
			BadgeText:    attachments.DraftItemBadgeText(it.Kind, effState, canResume, canRetry),
			ShowProgress: showProgress,
			MetaText:     text.JoinLiteral(" · ", metaParts...),
			ErrorCaption: errCaption,
		}
		allViews = append(allViews, iv)
		if isImg {
			imgViews = append(imgViews, iv)
			thumbViews = append(thumbViews, iv)
		} else if it.IsVideo {
			thumbViews = append(thumbViews, iv)
		} else {
			fileChipViews = append(fileChipViews, iv)
		}
	}

	canToggleOrig := !restoring && !snap.Sending && snap.CanToggleOriginal
	var origDisabledReason *corev1.Text
	if curImgs > 0 && !snap.CanToggleOriginal {
		origDisabledReason = text.Msg(text.KeyImageOriginalMissing)
	}
	var origTotalSizeText *corev1.Text
	if snap.Original && totalImageBytes > 0 {
		origTotalSizeText = attachments.FormatOriginalTotalSize(totalImageBytes)
	}

	imgFailureSummary := attachments.SummarizeImageFailures(imgProblems)
	failureSummary := imgFailureSummary
	if failureSummary == nil && firstFileErr != nil {
		failureSummary = firstFileErr
	}

	busy := restoring || snap.Sending || hasPendingPicks || anyBusy
	hasContent := strings.TrimSpace(snap.Text) != "" || len(snap.Items) > 0
	var sendBlocked, draftCapBlock *corev1.Text
	if hasFiles && !caps.SupportsFiles {
		allReady = false
		draftCapBlock = caps.FileUploadBlockedReason
		if draftCapBlock == nil {
			draftCapBlock = text.Msg(text.KeyAttachmentUpdateRequired)
		}
		sendBlocked = draftCapBlock
	} else if curImgs > 0 && !caps.SupportsImages {
		allReady = false
		draftCapBlock = caps.ImageUploadBlockedReason
		sendBlocked = draftCapBlock
	} else if curImgs > caps.MaxImages {
		allReady = false
		draftCapBlock = text.Msg(text.KeyAttachmentMaxImages, text.Int("count", int64(caps.MaxImages)))
		sendBlocked = draftCapBlock
	} else if curFiles > caps.MaxFiles {
		allReady = false
		draftCapBlock = text.Msg(text.KeyAttachmentMaxFiles, text.Int("count", int64(caps.MaxFiles)))
		sendBlocked = draftCapBlock
	} else if !allReady && firstFileErr != nil {
		sendBlocked = firstFileErr
	} else if !allReady && failureSummary != nil {
		sendBlocked = failureSummary
	}
	canSend := snap.OnlineReady && !snap.SessionExited && allReady && hasContent && sendBlocked == nil

	viewer := buildDraftImageViewerView(snap.ViewerOpen, snap.ViewerIndex, imgViews)

	var (
		bannerText     *corev1.Text
		bannerIsError  bool
		bannerCanRetry bool
	)
	switch {
	case snap.Notice != nil:
		bannerText = snap.Notice
	case snap.StorageError != nil:
		bannerText = snap.StorageError
		bannerIsError = true
		bannerCanRetry = snap.StorageErrorRetryable
	case imgFailureSummary != nil:
		bannerText = imgFailureSummary
		bannerIsError = true
	case firstVideoErr != nil:
		bannerText = firstVideoErr
		bannerIsError = true
	case draftCapBlock != nil:
		bannerText = draftCapBlock
		bannerIsError = true
	}

	return &corev1.AttachmentDraftView{
		Scope:                        cloneDraftScopeView(snap.Scope),
		Text:                         snap.Text,
		TextRevision:                 snap.TextRevision,
		Restoring:                    restoring,
		Sending:                      snap.Sending,
		HasPendingPicks:              hasPendingPicks,
		Original:                     snap.Original,
		CanToggleOriginal:            canToggleOrig,
		OriginalToggleDisabledReason: origDisabledReason,
		OriginalTotalSizeText:        origTotalSizeText,
		OriginalHint:                 text.Msg(text.KeyImageOriginalHint),
		FileMetadataNotice:           text.Msg(text.KeyAttachmentMetadata),
		ImageCount:                   curImgs,
		FileCount:                    curFiles,
		MaxImages:                    caps.MaxImages,
		MaxFileBytes:                 caps.MaxFileBytes,
		ImageCountText:               text.Plain(strconv.Itoa(int(curImgs)) + " / " + strconv.Itoa(int(caps.MaxImages))),
		FileCountText:                text.Plain(strconv.Itoa(int(curFiles)) + " / " + strconv.Itoa(int(caps.MaxFiles))),
		Items:                        allViews,
		Images:                       imgViews,
		Thumbs:                       thumbViews,
		FileChips:                    fileChipViews,
		Busy:                         busy,
		CanSend:                      canSend,
		SendBlockedReason:            sendBlocked,
		HasUnsavedContent:            strings.TrimSpace(snap.Text) != "" || len(snap.Items) > 0 || hasPendingPicks,
		BannerText:                   bannerText,
		BannerIsError:                bannerIsError,
		BannerCanRetry:               bannerCanRetry,
		CanPickImages:                canPickImages,
		CanPickFiles:                 canPickFiles,
		CanPickGallery:               canPickGallery,
		CanAttach:                    canAttach,
		AttachBlockedReason:          attachBlocked,
		LibraryRoom:                  room,
		GalleryAllowsVideo:           caps.SupportsFiles,
		GalleryAcceptMime:            attachments.GalleryAcceptMime(caps.SupportsFiles),
		ImagesPickBlockedReason:      imagesPickBlocked,
		FilesPickBlockedReason:       filesPickBlocked,
		GalleryBlockedReason:         galleryBlocked,
		ImageViewer:                  viewer,
	}
}

func buildDraftImageViewerView(open bool, curIdx int32, imgViews []*corev1.AttachmentDraftItemView) *corev1.DraftImageViewerView {
	total := int32(len(imgViews))
	out := &corev1.DraftImageViewerView{
		Open:       open,
		TotalCount: total,
	}
	if total == 0 {
		out.EmptyText = text.Msg(text.KeyImageViewerEmpty)
		return out
	}
	if curIdx < 0 {
		curIdx = 0
	} else if curIdx >= total {
		curIdx = total - 1
	}
	out.CurrentIndex = curIdx
	out.HasPrev = curIdx > 0
	out.HasNext = curIdx+1 < total
	out.PositionText = attachments.DraftViewerPositionText(curIdx, total)
	out.PositionA11Y = text.Msg(text.KeyImagePosition, text.Int("index", int64(curIdx+1)), text.Int("count", int64(total)))
	out.CurrentImage = imgViews[curIdx]
	return out
}
