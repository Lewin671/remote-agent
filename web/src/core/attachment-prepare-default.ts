import type { ImagePrepareOptions, PreparedImageOutput } from "../attachment-executor";
import { browserBackend, compressImage, prepareOriginal } from "../images";

export async function prepareImageDefault(
  blob: Blob,
  opts: ImagePrepareOptions,
): Promise<PreparedImageOutput> {
  if (opts.original) {
    const p = await prepareOriginal(blob, {
      maxSourceReadBytes: opts.maxSourceReadBytes,
      maxOriginalBytes: opts.maxOriginalBytes,
      reencodeJpegQuality: opts.originalReencodeJpegQuality,
    });
    return { bytes: p.bytes, format: p.format, width: p.width, height: p.height };
  }
  const p = await compressImage(blob, browserBackend, {
    maxSourceReadBytes: opts.maxSourceReadBytes,
    maxDimensionPx: opts.maxDimensionPx,
    maxCompressedBytes: opts.maxCompressedBytes,
    jpegQualities: opts.jpegQualities,
    shrinkPercent: opts.shrinkPercent,
    minDimensionPx: opts.minDimensionPx,
    transparentJpegFallback: opts.transparentJpegFallback,
  });
  return { bytes: p.bytes, format: p.format, width: p.width, height: p.height };
}
