import CoreImage
import CoreMedia
import CoreVideo
import ImageIO
import VideoToolbox

/// Fits the phone's screen into the TV's shape and encodes it as H.264. Used from one queue; frames come out on another thread.
final class Picture {
    let width: Int, height: Int
    var fill: Bool
    private let fps: Int
    private let onFrame: (_ data: Data, _ kind: Kind, _ ageMicros: Int64) -> Void
    private let context = CIContext(options: [.cacheIntermediates: false, .workingColorSpace: NSNull(), .outputColorSpace: NSNull()])
    private var pool: CVPixelBufferPool?
    private var encoder: VTCompressionSession?
    private var last: CVPixelBuffer?
    private var lastTime = CMTime.zero
    private var wantKey = true

    enum Kind { case delta, key, config }
    struct Failed: LocalizedError { let errorDescription: String? }

    init(width: Int, height: Int, fps: Int, kbps: Int, fill: Bool, onFrame: @escaping (Data, Kind, Int64) -> Void) throws {
        self.width = width
        self.height = height
        self.fps = fps
        self.fill = fill
        self.onFrame = onFrame
        let shape: [CFString: Any] = [
            kCVPixelBufferPixelFormatTypeKey: kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange,
            kCVPixelBufferWidthKey: width, kCVPixelBufferHeightKey: height,
            kCVPixelBufferIOSurfacePropertiesKey: [:] as CFDictionary, kCVPixelBufferMetalCompatibilityKey: true,
        ]
        CVPixelBufferPoolCreate(nil, [kCVPixelBufferPoolMinimumBufferCountKey: 2] as CFDictionary, shape as CFDictionary, &pool)
        let made = VTCompressionSessionCreate(allocator: nil, width: Int32(width), height: Int32(height), codecType: kCMVideoCodecType_H264,
            encoderSpecification: nil, imageBufferAttributes: nil, compressedDataAllocator: nil, outputCallback: nil, refcon: nil, compressionSessionOut: &encoder)
        guard made == noErr, let encoder, pool != nil else { throw Failed(errorDescription: "This phone cannot encode \(width)x\(height) video.") }
        let wishes: [CFString: Any] = [
            kVTCompressionPropertyKey_RealTime: true,
            kVTCompressionPropertyKey_ProfileLevel: kVTProfileLevel_H264_Baseline_AutoLevel,
            kVTCompressionPropertyKey_AllowFrameReordering: false,
            kVTCompressionPropertyKey_ExpectedFrameRate: fps,
            kVTCompressionPropertyKey_MaxKeyFrameIntervalDuration: 3,
        ]
        for (key, value) in wishes { VTSessionSetProperty(encoder, key: key, value: value as CFTypeRef) }
        setBitrate(kbps)
        VTCompressionSessionPrepareToEncodeFrames(encoder)
    }

    func setBitrate(_ kbps: Int) {
        guard let encoder else { return }
        VTSessionSetProperty(encoder, key: kVTCompressionPropertyKey_AverageBitRate, value: kbps * 1000 as CFNumber)
        // No second may carry more than half as much again.
        VTSessionSetProperty(encoder, key: kVTCompressionPropertyKey_DataRateLimits, value: [kbps * 1000 / 8 * 3 / 2, 1] as CFArray)
    }

    func requestKeyframe() {
        wantKey = true
        again(ifOlderThan: 0)
    }

    /// A new picture of the screen, which lies as `turned` says.
    func show(_ screen: CVPixelBuffer, turned: CGImagePropertyOrientation, at time: CMTime) {
        let now = CMClockGetTime(CMClockGetHostTimeClock())
        let old = (now - time).seconds
        let taken = old >= 0 && old < 0.5 ? time : now
        guard (taken - lastTime).seconds > 0.75 / Double(fps), let fitted = fit(screen, turned) else { return }
        last = fitted
        encode(fitted, at: taken)
    }

    /// iOS sends nothing while the screen is still, but a TV needs to go on receiving.
    func again(ifOlderThan seconds: Double = 0.1) {
        let now = CMClockGetTime(CMClockGetHostTimeClock())
        if let last, (now - lastTime).seconds > seconds { encode(last, at: now) }
    }

    /// Whole, with black around it; or, when filling and the phone lies on its side, over the whole TV with the overhang cut off.
    /// That cuts the sides of a phone, and the top and bottom of an iPad.
    private func fit(_ screen: CVPixelBuffer, _ turned: CGImagePropertyOrientation) -> CVPixelBuffer? {
        var image = CIImage(cvPixelBuffer: screen).oriented(turned)
        image = image.transformed(by: CGAffineTransform(translationX: -image.extent.minX, y: -image.extent.minY))
        let from = image.extent.size, to = CGSize(width: width, height: height)
        guard from.width > 0, from.height > 0, let pool else { return nil }
        var shown = from
        if fill, from.width > from.height { // only the middle that has the TV's shape
            shown = CGSize(width: min(from.width, from.height * to.width / to.height), height: min(from.height, from.width * to.height / to.width))
            let middle = CGRect(x: (from.width - shown.width) / 2, y: (from.height - shown.height) / 2, width: shown.width, height: shown.height)
            image = image.cropped(to: middle).transformed(by: CGAffineTransform(translationX: -middle.minX, y: -middle.minY))
        }
        let scale = min(to.width / shown.width, to.height / shown.height)
        image = image.transformed(by: CGAffineTransform(scaleX: scale, y: scale)
            .concatenating(CGAffineTransform(translationX: (to.width - shown.width * scale) / 2, y: (to.height - shown.height * scale) / 2)))
        let all = CGRect(origin: .zero, size: to)
        var out: CVPixelBuffer?
        guard CVPixelBufferPoolCreatePixelBuffer(nil, pool, &out) == kCVReturnSuccess, let out else { return nil }
        for (key, value) in [(kCVImageBufferYCbCrMatrixKey, kCVImageBufferYCbCrMatrix_ITU_R_709_2), (kCVImageBufferColorPrimariesKey, kCVImageBufferColorPrimaries_ITU_R_709_2),
                             (kCVImageBufferTransferFunctionKey, kCVImageBufferTransferFunction_ITU_R_709_2)] {
            CVBufferSetAttachment(out, key, value, .shouldPropagate)
        }
        // render(_:to:) can return before the picture is there, and the encoder would then take an empty one.
        let place = CIRenderDestination(pixelBuffer: out)
        place.colorSpace = nil
        let whole = image.composited(over: CIImage(color: .black).cropped(to: all)).cropped(to: all)
        guard let task = try? context.startTask(toRender: whole, from: all, to: place, at: .zero), (try? task.waitUntilCompleted()) != nil else { return nil }
        return out
    }

    private func encode(_ picture: CVPixelBuffer, at wanted: CMTime) {
        guard let encoder else { return }
        let time = max(wanted, lastTime + CMTime(value: 1, timescale: 1000))
        lastTime = time
        let options = wantKey ? [kVTEncodeFrameOptionKey_ForceKeyFrame: true] as CFDictionary : nil
        wantKey = false
        let send = onFrame
        VTCompressionSessionEncodeFrame(encoder, imageBuffer: picture, presentationTimeStamp: time, duration: .invalid, frameProperties: options, infoFlagsOut: nil) { status, _, sample in
            guard status == noErr, let sample, CMSampleBufferDataIsReady(sample) else { return }
            Self.unpack(sample, since: time, send)
        }
    }

    /// VideoToolbox puts a length before each part of a frame; the engine takes start codes.
    private static func unpack(_ sample: CMSampleBuffer, since time: CMTime, _ send: (Data, Kind, Int64) -> Void) {
        let start = Data([0, 0, 0, 1])
        let notes = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: false) as? [[CFString: Any]]
        let key = !(notes?.first?[kCMSampleAttachmentKey_NotSync] as? Bool ?? false)
        if key, let format = CMSampleBufferGetFormatDescription(sample) {
            var config = Data()
            for index in 0..<2 {
                var bytes: UnsafePointer<UInt8>?, size = 0
                if CMVideoFormatDescriptionGetH264ParameterSetAtIndex(format, parameterSetIndex: index, parameterSetPointerOut: &bytes, parameterSetSizeOut: &size,
                    parameterSetCountOut: nil, nalUnitHeaderLengthOut: nil) == noErr, let bytes { config += start + Data(bytes: bytes, count: size) }
            }
            send(config, .config, 0)
        }
        guard let block = CMSampleBufferGetDataBuffer(sample) else { return }
        let size = CMBlockBufferGetDataLength(block)
        var data = Data(count: size)
        guard data.withUnsafeMutableBytes({ CMBlockBufferCopyDataBytes(block, atOffset: 0, dataLength: size, destination: $0.baseAddress!) }) == noErr else { return }
        var at = 0
        while at + 4 <= size {
            let length = data[at..<at + 4].reduce(0) { $0 << 8 | Int($1) }
            data.replaceSubrange(at..<at + 4, with: start) // the same four bytes long
            at += 4 + length
        }
        let age = (CMClockGetTime(CMClockGetHostTimeClock()) - time).seconds
        send(data, key ? .key : .delta, Int64(max(0, age) * 1_000_000))
    }

    func close() {
        if let encoder { VTCompressionSessionInvalidate(encoder) }
        encoder = nil
        last = nil
    }
}
