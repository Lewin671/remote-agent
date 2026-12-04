// Preparing a picked image for the computer (architecture §17,
// docs/session-images.md 「从客户端发图片」): pure platform decoder/encoder
// driven by Core's `AttachmentPrepareImageEffect` parameters.
//
// Pixels are read and written with ImageIO and CoreGraphics, which the
// phone and the Mac both have, so `swift test` holds this to its rules:
//
//   - a photo is never decoded at its full size unless it is sent at that
//     size: ImageIO samples it down while decoding, to the long side asked
//     for by Core and never past the pixel budget;
//   - the picture is turned upright by its orientation tag, since the tag
//     goes with the rest of the metadata;
//   - nothing of the source's metadata is written, and what ImageIO adds on
//     its own is taken out again (`stripJpeg`, `stripPng`), so no location
//     leaves the phone;
//   - Core enforces concurrency 1 on the prepare queue; this module also
//     serializes decodes on a private queue as a safety guard.
import CoreGraphics
import Foundation
import ImageIO
import RAProto
import UniformTypeIdentifiers

/// An image prepared on the phone from what was picked, ready for chunked upload.
public struct PreparedImage: Equatable, Sendable {
    public var bytes: Data
    public var format: PBImageFormat
    public var width: Int
    public var height: Int

    public init(bytes: Data, format: PBImageFormat, width: Int, height: Int) {
        self.bytes = bytes
        self.format = format
        self.width = width
        self.height = height
    }
}

/// A picked image that is too large to read or to send.
public struct ImageTooLarge: Error, LocalizedError, Equatable {
    let localized: LocalizedMessage
    public let ioKind: PBAttachmentIOErrorKind
    public var message: String { localized.resolve() }
    public init(_ message: String, ioKind: PBAttachmentIOErrorKind = .originalTooLarge) {
        localized = LocalizedMessage(raw: message)
        self.ioKind = ioKind
    }
    public init(_ message: LocalizedMessage, ioKind: PBAttachmentIOErrorKind = .originalTooLarge) {
        localized = message
        self.ioKind = ioKind
    }

    public static func == (lhs: ImageTooLarge, rhs: ImageTooLarge) -> Bool {
        lhs.localized == rhs.localized && lhs.ioKind == rhs.ioKind
    }
    public var errorDescription: String? { message }
}

/// Maps platform/file/image preparation errors to Core's structured `PBAttachmentIOErrorKind`.
public func attachmentIOErrorKind(for error: Error) -> PBAttachmentIOErrorKind {
    if let e = error as? AttachmentFileIOError { return e.kind }
    if let e = error as? ImageTooLarge { return e.ioKind }
    if let e = error as? UserError, let kind = e.problemKind {
        switch kind {
        case .originalTooLarge: return .originalTooLarge
        case .compressedTooLarge: return .compressedTooLarge
        case .dimensions: return .dimensions
        case .sourceMissing: return .sourceMissing
        case .decode: return .decode
        case .storageFull: return .storageFull
        default: return .other
        }
    }
    if isStorageFullError(error) { return .storageFull }
    if isMissingFileError(error) { return .sourceMissing }
    return .other
}

private func anyUnderlyingNSError(_ error: Error, matching predicate: (NSError) -> Bool) -> Bool {
    var stack: [NSError] = [error as NSError]
    var seen = Set<ObjectIdentifier>()
    while let ns = stack.popLast() {
        guard seen.insert(ObjectIdentifier(ns)).inserted else { continue }
        if predicate(ns) { return true }
        if let underlying = ns.userInfo[NSUnderlyingErrorKey] as? NSError { stack.append(underlying) }
        if let multiple = ns.userInfo[NSMultipleUnderlyingErrorsKey] as? [NSError] { stack.append(contentsOf: multiple) }
    }
    return false
}

/// Returns true when `error` or any underlying `NSError` reports out-of-space / disk-quota exhaustion.
public func isStorageFullError(_ error: Error) -> Bool {
    anyUnderlyingNSError(error) { ns in
        (ns.domain == NSCocoaErrorDomain && ns.code == NSFileWriteOutOfSpaceError)
            || (ns.domain == NSPOSIXErrorDomain && (ns.code == Int(ENOSPC) || ns.code == Int(EDQUOT)))
    }
}

/// Returns true when `error` or any underlying `NSError` reports a missing file or path.
public func isMissingFileError(_ error: Error) -> Bool {
    anyUnderlyingNSError(error) { ns in
        (ns.domain == NSCocoaErrorDomain && (ns.code == NSFileReadNoSuchFileError || ns.code == NSFileNoSuchFileError))
            || (ns.domain == NSPOSIXErrorDomain && ns.code == Int(ENOENT))
    }
}

/// OS picker / pasteboard safety cap (80 MiB) to avoid OOM before Core receives a candidate.
public let maxPickerReadBytes: Int64 = 80 * 1024 * 1024

/// Core-supplied image preparation policy from `AttachmentPrepareImageEffect`.
public struct ImagePrepareParams: Equatable, Sendable {
    public var original: Bool
    public var maxOriginalBytes: Int64
    public var maxDimensionPx: Int
    public var maxCompressedBytes: Int
    public var maxSourceReadBytes: Int64
    public var jpegQualities: [Int]
    public var shrinkPercent: Int
    public var minDimensionPx: Int
    public var transparentJpegFallback: Bool
    public var originalReencodeJpegQuality: Int

    public init(
        original: Bool,
        maxOriginalBytes: Int64,
        maxDimensionPx: Int,
        maxCompressedBytes: Int,
        maxSourceReadBytes: Int64,
        jpegQualities: [Int],
        shrinkPercent: Int,
        minDimensionPx: Int,
        transparentJpegFallback: Bool,
        originalReencodeJpegQuality: Int
    ) {
        self.original = original
        self.maxOriginalBytes = maxOriginalBytes
        self.maxDimensionPx = maxDimensionPx
        self.maxCompressedBytes = maxCompressedBytes
        self.maxSourceReadBytes = maxSourceReadBytes
        self.jpegQualities = jpegQualities
        self.shrinkPercent = shrinkPercent
        self.minDimensionPx = minDimensionPx
        self.transparentJpegFallback = transparentJpegFallback
        self.originalReencodeJpegQuality = originalReencodeJpegQuality
    }

    public init(effect: PBAttachmentPrepareImageEffect) {
        self.init(
            original: effect.original,
            maxOriginalBytes: effect.maxOriginalBytes,
            maxDimensionPx: Int(effect.maxDimensionPx),
            maxCompressedBytes: Int(effect.maxCompressedBytes),
            maxSourceReadBytes: effect.maxSourceReadBytes,
            jpegQualities: effect.jpegQualities.map(Int.init),
            shrinkPercent: Int(effect.shrinkPercent),
            minDimensionPx: Int(effect.minDimensionPx),
            transparentJpegFallback: effect.transparentJpegFallback,
            originalReencodeJpegQuality: Int(effect.originalReencodeJpegQuality)
        )
    }
}

/// Refuses a source payload larger than `maxSourceReadBytes`.
/// Reports `.originalTooLarge` in original mode and `.dimensions` in compressed mode.
public func checkSourceReadLimit(bytes: Int64, original: Bool, maxSourceReadBytes: Int64) throws {
    guard maxSourceReadBytes > 0, bytes > maxSourceReadBytes else { return }
    let mb = max(1, Int(maxSourceReadBytes / 1024 / 1024))
    throw ImageTooLarge(
        L10nMessage.imageIosImageExceedsMb(count: mb),
        ioKind: original ? .originalTooLarge : .dimensions
    )
}

/// Reads a picked file, unless it is larger than `maxBytes`: its size is asked for first,
/// so that such a file never comes into memory.
public func readPicked(_ file: URL, maxBytes: Int64 = maxPickerReadBytes) throws -> Data {
    let size = try FileManager.default.attributesOfItem(atPath: file.path)[.size] as? Int64 ?? 0
    try checkSourceReadLimit(bytes: size, original: false, maxSourceReadBytes: maxBytes)
    return try Data(contentsOf: file)
}

/// Pixels this process may decode at once: the fixed cap, and a share of
/// the memory that leaves room for a second copy and the encoded bytes.
func pixelBudget(physicalMemory: UInt64 = ProcessInfo.processInfo.physicalMemory) -> Int64 {
    min(maxDecodePixels, Int64(clamping: physicalMemory / 64))
}

private let undecodable = UserError(L10nMessage.imageIosCannotDecodeThisImage(), problemKind: .decode)

private func hasAlpha(_ image: CGImage) -> Bool {
    switch image.alphaInfo {
    case .none, .noneSkipFirst, .noneSkipLast: return false
    default: return true
    }
}

/// A bitmap to draw into: the image's own colors when they are RGB, sRGB otherwise.
private func canvas(width: Int, height: Int, like image: CGImage) -> CGContext? {
    var space = CGColorSpace(name: CGColorSpace.sRGB)!
    if let own = image.colorSpace, own.model == .rgb, own.supportsOutput { space = own }
    let info = hasAlpha(image) ? CGImageAlphaInfo.premultipliedLast : .noneSkipLast
    return CGContext(
        data: nil, width: width, height: height, bitsPerComponent: 8, bytesPerRow: 0, space: space, bitmapInfo: info.rawValue)
}

/// The picture at another size.
func scaled(_ image: CGImage, width: Int, height: Int) throws -> CGImage {
    guard let ctx = canvas(width: width, height: height, like: image) else { throw undecodable }
    ctx.interpolationQuality = .high
    ctx.draw(image, in: CGRect(x: 0, y: 0, width: width, height: height))
    guard let out = ctx.makeImage() else { throw undecodable }
    return out
}

/// Whether any pixel is not fully opaque. The file's alpha flag only says there is an alpha channel,
/// so after the cheap layout check the pixels are drawn once into an RGBA bitmap and their alpha bytes read.
func hasTransparentPixel(_ image: CGImage) -> Bool {
    guard hasAlpha(image) else { return false }
    let (w, h) = (image.width, image.height)
    guard let ctx = CGContext(
        data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: CGColorSpace(name: CGColorSpace.sRGB)!,
        bitmapInfo: CGImageAlphaInfo.premultipliedLast.rawValue), let data = ctx.data
    else { return true }  // cannot tell: keep the alpha
    ctx.draw(image, in: CGRect(x: 0, y: 0, width: w, height: h))
    let px = data.bindMemory(to: UInt8.self, capacity: w * h * 4)
    var i = 3
    while i < w * h * 4 {
        if px[i] != 255 { return true }
        i += 4
    }
    return false
}

/// The picture with its transparent pixels flattened onto white, as opaque pixels JPEG can take.
func flattenedOnWhite(_ image: CGImage) throws -> CGImage {
    let (w, h) = (image.width, image.height)
    var space = CGColorSpace(name: CGColorSpace.sRGB)!
    if let own = image.colorSpace, own.model == .rgb, own.supportsOutput { space = own }
    guard let ctx = CGContext(
        data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: 0, space: space,
        bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)
    else { throw undecodable }
    ctx.setFillColor(red: 1, green: 1, blue: 1, alpha: 1)
    ctx.fill(CGRect(x: 0, y: 0, width: w, height: h))
    ctx.draw(image, in: CGRect(x: 0, y: 0, width: w, height: h))
    guard let out = ctx.makeImage() else { throw undecodable }
    return out
}

/// The stored picture turned upright by orientation `o` (1 to 8), pixel by
/// pixel. Only for the tags ImageIO does not act on itself (a PNG's eXIf, a
/// WebP's EXIF chunk); it turns the others while decoding.
func oriented(_ image: CGImage, orientation o: Int) throws -> CGImage {
    guard (2...8).contains(o) else { return image }
    let (w, h) = (image.width, image.height)
    let (dw, dh) = swapsSides(orientation: o) ? (h, w) : (w, h)
    guard let src = canvas(width: w, height: h, like: image), let dst = canvas(width: dw, height: dh, like: image) else { throw undecodable }
    src.draw(image, in: CGRect(x: 0, y: 0, width: w, height: h))
    guard let from = src.data, let to = dst.data else { throw undecodable }
    let (srcRow, dstRow) = (src.bytesPerRow, dst.bytesPerRow)
    let a = from.bindMemory(to: UInt32.self, capacity: srcRow * h / 4)
    let b = to.bindMemory(to: UInt32.self, capacity: dstRow * dh / 4)
    for dy in 0..<dh {
        for dx in 0..<dw {
            let (sx, sy): (Int, Int)
            switch o {
            case 2: (sx, sy) = (w - 1 - dx, dy)
            case 3: (sx, sy) = (w - 1 - dx, h - 1 - dy)
            case 4: (sx, sy) = (dx, h - 1 - dy)
            case 5: (sx, sy) = (dy, dx)
            case 6: (sx, sy) = (dy, dw - 1 - dx)
            case 7: (sx, sy) = (dh - 1 - dy, dw - 1 - dx)
            default: (sx, sy) = (dh - 1 - dy, dx)
            }
            b[dy * dstRow / 4 + dx] = a[sy * srcRow / 4 + sx]
        }
    }
    guard let out = dst.makeImage() else { throw undecodable }
    return out
}

/// A decoded picture, the sample size it was decoded at (1: full size), and
/// whether the file has transparency.
struct DecodedImage {
    var image: CGImage
    var sample: Int
    var alpha: Bool
}

private func source(_ data: Data) -> (CGImageSource, w: Int, h: Int, orientation: Int, alpha: Bool)? {
    guard let src = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
        CGImageSourceGetCount(src) > 0,
        let props = CGImageSourceCopyPropertiesAtIndex(src, 0, nil) as? [CFString: Any],
        let w = props[kCGImagePropertyPixelWidth] as? Int, let h = props[kCGImagePropertyPixelHeight] as? Int, w > 0, h > 0
    else { return nil }
    return (src, w, h, props[kCGImagePropertyOrientation] as? Int ?? 1, props[kCGImagePropertyHasAlpha] as? Bool ?? false)
}

/// The size of encoded image bytes as stored, before any orientation; nil when they do not read.
public func imagePixelSize(_ data: Data) -> (w: Int, h: Int)? {
    source(data).map { ($0.w, $0.h) }
}

/// Decodes and turns the picture upright, at most `maxLong` on its long
/// side (0: full size), never more than `budget` pixels.
func decodeUpright(_ data: Data, maxLong: Int, budget: Int64? = nil) throws -> DecodedImage {
    guard let (src, w, h, tagged, alpha) = source(data) else { throw undecodable }
    let sample = try decodeSample(w: w, h: h, minLong: 0, pixelBudget: budget ?? pixelBudget())
    var long = max(w, h) / sample
    if maxLong > 0 { long = min(long, maxLong) }
    let options: [CFString: Any] = [
        kCGImageSourceCreateThumbnailFromImageAlways: true,
        kCGImageSourceCreateThumbnailWithTransform: true,
        kCGImageSourceThumbnailMaxPixelSize: max(1, long),
        kCGImageSourceShouldCacheImmediately: true,
    ]
    guard var image = CGImageSourceCreateThumbnailAtIndex(src, 0, options as CFDictionary) else { throw undecodable }
    if tagged == 1, detectFormat(data) != nil {
        let own = orientationOf(data)
        if own != 1 { image = try oriented(image, orientation: own) }
    }
    return DecodedImage(image: image, sample: sample, alpha: alpha)
}

/// Encodes as PNG or as JPEG at `quality` (1 to 100), with nothing but the pixels and their color profile.
func encodeImage(_ image: CGImage, png: Bool, quality: Int) throws -> Data {
    let failed = UserError(L10nMessage.imageIosCouldNotEncodeThisImage(), problemKind: .decode)
    let out = NSMutableData()
    let type = (png ? UTType.png : UTType.jpeg).identifier as CFString
    guard let dest = CGImageDestinationCreateWithData(out, type, 1, nil) else { throw failed }
    let options: [CFString: Any] = png ? [:] : [kCGImageDestinationLossyCompressionQuality: Double(quality) / 100]
    CGImageDestinationAddImage(dest, image, options as CFDictionary)
    guard CGImageDestinationFinalize(dest) else { throw failed }
    return png ? try stripPng(out as Data) : try stripJpeg(out as Data)
}

/// Prepares one picked image using the exact policy supplied by Core's `AttachmentPrepareImageEffect`.
public func prepareImageNow(_ data: Data, params: ImagePrepareParams, budget: Int64? = nil) throws -> PreparedImage {
    try prepareImageObserved(data, params: params, budget: budget, onCompressAttempt: nil)
}

/// `prepareImageNow` that reports every encode attempt (width, height, quality, isPng); the observer is for tests only.
func prepareImageObserved(
    _ data: Data,
    params: ImagePrepareParams,
    budget: Int64? = nil,
    onCompressAttempt: ((Int, Int, Int, Bool) -> Void)?
) throws -> PreparedImage {
    try checkSourceReadLimit(bytes: Int64(data.count), original: params.original, maxSourceReadBytes: params.maxSourceReadBytes)
    let tooLarge = ImageTooLarge(
        L10nMessage.imageIosOriginalExceedsMb(count: max(1, Int(params.maxOriginalBytes / 1024 / 1024))),
        ioKind: .originalTooLarge
    )
    if params.original {
        if let clean = try stripOriginal(data), let format = detectFormat(clean) {
            if Int64(clean.count) > params.maxOriginalBytes { throw tooLarge }
            let size = imagePixelSize(clean)
            return PreparedImage(bytes: clean, format: format, width: size?.w ?? 0, height: size?.h ?? 0)
        }
        let turned = detectFormat(data) != nil
        let d = try decodeUpright(data, maxLong: 0, budget: budget)
        let png = d.alpha && hasTransparentPixel(d.image)
        let reencodeQuality = turned ? 100 : max(1, min(100, params.originalReencodeJpegQuality))
        let source = d.alpha && !png ? try flattenedOnWhite(d.image) : d.image
        let out = try encodeImage(source, png: png, quality: reencodeQuality)
        if Int64(out.count) > params.maxOriginalBytes { throw tooLarge }
        return PreparedImage(bytes: out, format: png ? .png : .jpeg, width: d.image.width, height: d.image.height)
    }

    let d = try decodeUpright(data, maxLong: params.maxDimensionPx, budget: budget)
    var image = d.image
    let png = d.alpha && hasTransparentPixel(image)
    if d.alpha && !png { image = try flattenedOnWhite(image) }
    let qualities = (params.jpegQualities.isEmpty ? [85] : params.jpegQualities).map { max(1, min(100, $0)) }
    let lowestQuality = qualities.last!
    let minDim = max(1, params.minDimensionPx)
    let shrinkPct = (1...99).contains(params.shrinkPercent) ? params.shrinkPercent : 80
    let initW = image.width
    let initH = image.height

    // Phase 1: try the quality ladder once at the initial scaled size (PNG skips quality loop).
    if png {
        onCompressAttempt?(image.width, image.height, 100, true)
        let out = try encodeImage(image, png: true, quality: 100)
        if out.count <= params.maxCompressedBytes {
            return PreparedImage(bytes: out, format: .png, width: image.width, height: image.height)
        }
    } else {
        for q in qualities {
            onCompressAttempt?(image.width, image.height, q, false)
            let out = try encodeImage(image, png: false, quality: q)
            if out.count <= params.maxCompressedBytes {
                return PreparedImage(bytes: out, format: .jpeg, width: image.width, height: image.height)
            }
        }
    }

    // Phase 2: shrink at fixed lowest quality (or PNG) down to minDimensionPx.
    var longSide = max(image.width, image.height)
    while longSide > minDim {
        var nextLong = max(minDim, (longSide * shrinkPct) / 100)
        if nextLong >= longSide { nextLong = longSide - 1 }
        let (nextW, nextH): (Int, Int)
        if initW >= initH {
            nextW = nextLong
            nextH = max(1, Int((Double(initH) * Double(nextLong) / Double(initW)).rounded()))
        } else {
            nextH = nextLong
            nextW = max(1, Int((Double(initW) * Double(nextLong) / Double(initH)).rounded()))
        }
        image = try scaled(image, width: nextW, height: nextH)
        longSide = max(image.width, image.height)
        onCompressAttempt?(image.width, image.height, png ? 100 : lowestQuality, png)
        let out = try encodeImage(image, png: png, quality: lowestQuality)
        if out.count <= params.maxCompressedBytes {
            return PreparedImage(bytes: out, format: png ? .png : .jpeg, width: image.width, height: image.height)
        }
    }
    // Real transparency that no PNG size within the floor could fit: JPEG on white, whole ladder at this size.
    if png && params.transparentJpegFallback {
        let flat = try flattenedOnWhite(image)
        for q in qualities {
            onCompressAttempt?(flat.width, flat.height, q, false)
            let out = try encodeImage(flat, png: false, quality: q)
            if out.count <= params.maxCompressedBytes {
                return PreparedImage(bytes: out, format: .jpeg, width: flat.width, height: flat.height)
            }
        }
    }
    throw ImageTooLarge(L10nMessage.imageCompressedTooLarge(), ioKind: .compressedTooLarge)
}

/// One image is prepared at a time, off whatever thread asked.
private let preparing = DispatchQueue(label: "remote-agent.image-prepare", qos: .userInitiated)

/// Prepares one picked image (`prepareImageNow`) after the ones asked for before it.
public func prepareImage(
    _ data: Data,
    params: ImagePrepareParams
) async throws -> PreparedImage {
    try await withCheckedThrowingContinuation { done in
        preparing.async {
            done.resume(with: Result {
                try autoreleasepool {
                    try prepareImageNow(data, params: params)
                }
            })
        }
    }
}

/// A small picture of encoded image bytes, upright, for a thumbnail: decoded at that size, not from the whole picture.
public func thumbnailImage(_ data: Data, maxLong: Int) -> CGImage? {
    guard let (src, _, _, _, _) = source(data) else { return nil }
    let options: [CFString: Any] = [
        kCGImageSourceCreateThumbnailFromImageAlways: true,
        kCGImageSourceCreateThumbnailWithTransform: true,
        kCGImageSourceThumbnailMaxPixelSize: maxLong,
        kCGImageSourceShouldCacheImmediately: true,
    ]
    return CGImageSourceCreateThumbnailAtIndex(src, 0, options as CFDictionary)
}

/// Encodes a stripped upright thumbnail (JPEG) for compact persistence under `thumb_ref`,
/// honoring Core's `thumbnail_max_dimension_px`, `thumbnail_jpeg_quality`, and `thumbnail_skip_bytes`.
public func thumbnailData(_ data: Data, maxLong: Int, jpegQuality: Int, skipBytes: Int64) -> Data? {
    if skipBytes > 0, Int64(data.count) <= skipBytes { return data }
    guard maxLong > 0 else { return data }
    if let size = imagePixelSize(data), max(size.w, size.h) <= maxLong { return data }
    guard let cg = thumbnailImage(data, maxLong: maxLong) else { return nil }
    let q = max(1, min(100, jpegQuality))
    guard let encoded = try? encodeImage(cg, png: false, quality: q), !encoded.isEmpty else { return data }
    return encoded.count < data.count ? encoded : data
}
