// A QR code drawn on the device with Core Image (Android draws its own
// with ZXing): error correction M, as every client's pairing code.
import CoreImage
import CoreImage.CIFilterBuiltins
import SwiftUI
import UIKit

enum SharedCoreImage {
    /// Shared CoreImage context reused across QR rendering and menu blurs to avoid
    /// compiling a fresh Metal pipeline on every render or long press.
    static let context = CIContext(options: [.cacheIntermediates: false])
}

enum QRCode {
    /// The code for `text`, one pixel a module, or nil when it does not fit a code.
    static func image(_ text: String) -> CGImage? {
        let filter = CIFilter.qrCodeGenerator()
        filter.message = Data(text.utf8)
        filter.correctionLevel = "M"
        guard let output = filter.outputImage else { return nil }
        return SharedCoreImage.context.createCGImage(output, from: output.extent)
    }
}

/// A QR code on white, whatever the theme: a scanner needs dark on light.
/// The modules are scaled without smoothing, so their edges stay sharp.
struct QRCodeView: View {
    let text: String
    let label: String
    @State private var renderedImage: CGImage?

    var body: some View {
        Group {
            if let image = renderedImage {
                Image(decorative: image, scale: 1).interpolation(.none).resizable().scaledToFit()
            } else {
                Color.white
            }
        }
        .onChange(of: text, initial: true) { _, next in
            renderedImage = QRCode.image(next)
        }
        .padding(12)
        .frame(width: 170, height: 170)
        .background(.white, in: RoundedRectangle(cornerRadius: DS.Radius.card, style: .continuous))
        .floatShadow(in: RoundedRectangle(cornerRadius: DS.Radius.card, style: .continuous))
        .accessibilityElement()
        .accessibilityLabel(label)
        .accessibilityAddTraits(.isImage)
    }
}
