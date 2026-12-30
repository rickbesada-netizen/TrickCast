import Accelerate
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
            kCVPixelBufferIOSurfacePropertiesKey: [:] as CFDictionary,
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
    /// That cuts the sides of a phone, and the top and bottom of an iPad. Done by the processor: nothing is ever half drawn, and
    /// it needs little memory.
    private func fit(_ screen: CVPixelBuffer, _ turned: CGImagePropertyOrientation) -> CVPixelBuffer? {
        let kind = CVPixelBufferGetPixelFormatType(screen)
        let full = kind == kCVPixelFormatType_420YpCbCr8BiPlanarFullRange
        guard full || kind == kCVPixelFormatType_420YpCbCr8BiPlanarVideoRange, let pool else { return nil }
        var made: CVPixelBuffer?
        guard CVPixelBufferPoolCreatePixelBuffer(nil, pool, &made) == kCVReturnSuccess, let out = made else { return nil }
        CVPixelBufferLockBaseAddress(screen, .readOnly)
        CVPixelBufferLockBaseAddress(out, [])
        defer {
            CVPixelBufferUnlockBaseAddress(out, [])
            CVPixelBufferUnlockBaseAddress(screen, .readOnly)
        }

        // How the phone's picture lies once turned upright, in whole pairs of dots, as colour has half the detail.
        let turn: Int
        switch turned {
        case .right, .rightMirrored: turn = kRotate90DegreesClockwise
        case .left, .leftMirrored: turn = kRotate90DegreesCounterClockwise
        case .down, .downMirrored: turn = kRotate180DegreesClockwise
        default: turn = kRotate0DegreesClockwise
        }
        let sideways = turn == kRotate90DegreesClockwise || turn == kRotate90DegreesCounterClockwise
        let rawWidth = CVPixelBufferGetWidth(screen) & ~1, rawHeight = CVPixelBufferGetHeight(screen) & ~1
        let from = (width: sideways ? rawHeight : rawWidth, height: sideways ? rawWidth : rawHeight)
        guard from.width > 1, from.height > 1 else { return nil }
        var shown = from
        if fill, from.width > from.height {
            shown.width = Self.even(min(from.width, from.height * width / height))
            shown.height = Self.even(min(from.height, from.width * height / width))
        }
        var to = (width: width, height: height)
        if shown.width * height > shown.height * width {
            to.height = max(2, Self.even(shown.height * width / shown.width))
        } else {
            to.width = max(2, Self.even(shown.width * height / shown.height))
        }
        let cutX = Self.even((from.width - shown.width) / 2), cutY = Self.even((from.height - shown.height) / 2)
        let placeX = Self.even((width - to.width) / 2), placeY = Self.even((height - to.height) / 2)

        for plane in 0..<2 { // brightness; then colour, two bytes a dot at half the size
            let half = plane + 1, bytes = plane + 1
            guard let source = CVPixelBufferGetBaseAddressOfPlane(screen, plane), let target = CVPixelBufferGetBaseAddressOfPlane(out, plane) else { return nil }
            let targetRow = CVPixelBufferGetBytesPerRowOfPlane(out, plane)
            memset(target, plane == 0 ? 16 : 128, targetRow * CVPixelBufferGetHeightOfPlane(out, plane)) // black
            var picture = vImage_Buffer(data: source, height: vImagePixelCount(rawHeight / half), width: vImagePixelCount(rawWidth / half),
                                        rowBytes: CVPixelBufferGetBytesPerRowOfPlane(screen, plane))
            if turn != kRotate0DegreesClockwise {
                let row = from.width / half * bytes
                if turning[plane].count != row * (from.height / half) { turning[plane] = [UInt8](repeating: 0, count: row * (from.height / half)) }
                let worked = turning[plane].withUnsafeMutableBytes { room -> Bool in
                    var upright = vImage_Buffer(data: room.baseAddress!, height: vImagePixelCount(from.height / half), width: vImagePixelCount(from.width / half), rowBytes: row)
                    let turned: vImage_Error = plane == 0 ? vImageRotate90_Planar8(&picture, &upright, UInt8(turn), 0, vImage_Flags(kvImageNoFlags))
                        : vImageRotate90_Planar16U(&picture, &upright, UInt8(turn), 0, vImage_Flags(kvImageNoFlags))
                    return turned == kvImageNoError
                }
                guard worked else { return nil }
            }
            let flags = vImage_Flags(kvImageNoFlags)
            func draw(_ whole: UnsafeMutableRawPointer, _ row: Int) -> Bool {
                let partAt: Int = (cutY / half) * row + (cutX / half) * bytes
                let areaAt: Int = (placeY / half) * targetRow + (placeX / half) * bytes
                var part = vImage_Buffer(data: whole.advanced(by: partAt), height: vImagePixelCount(shown.height / half),
                                         width: vImagePixelCount(shown.width / half), rowBytes: row)
                var area = vImage_Buffer(data: target.advanced(by: areaAt), height: vImagePixelCount(to.height / half),
                                         width: vImagePixelCount(to.width / half), rowBytes: targetRow)
                let scaled: vImage_Error = plane == 0 ? vImageScale_Planar8(&part, &area, nil, flags) : vImageScale_CbCr8(&part, &area, nil, flags)
                guard scaled == kvImageNoError else { return false }
                guard full else { return true }
                // The phone uses every number from 0 to 255; TVs expect 16 to 235, or 240 for colour.
                area.width *= vImagePixelCount(bytes)
                var same = area
                let table: [UInt8] = plane == 0 ? Self.brightness : Self.colour
                return vImageTableLookUp_Planar8(&same, &area, table, flags) == kvImageNoError
            }
            let worked = turn == kRotate0DegreesClockwise ? draw(source, picture.rowBytes)
                : turning[plane].withUnsafeMutableBytes { draw($0.baseAddress!, from.width / half * bytes) }
            guard worked else { return nil }
        }
        CVBufferPropagateAttachments(screen, out)
        return out
    }

    private var turning: [[UInt8]] = [[], []]
    private static let brightness: [UInt8] = (0..<256).map { (n: Int) -> UInt8 in UInt8(16 + (n * 219 + 127) / 255) }
    private static let colour: [UInt8] = (0..<256).map { (n: Int) -> UInt8 in
        let away = Double(n - 128) * 224.0 / 255.0
        return UInt8(away.rounded() + 128.0)
    }
    private static func even(_ n: Int) -> Int { n & ~1 }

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
