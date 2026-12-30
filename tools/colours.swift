// Prints the colours at a few places in a film's first picture, for iphone_test.py.
import AVFoundation
let maker = AVAssetImageGenerator(asset: AVURLAsset(url: URL(fileURLWithPath: CommandLine.arguments[1])))
let picture = try maker.copyCGImage(at: .zero, actualTime: nil)
let w = picture.width, h = picture.height
var dots = [UInt8](repeating: 0, count: w * h * 4)
CGContext(data: &dots, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4, space: CGColorSpace(name: CGColorSpace.sRGB)!, bitmapInfo: CGImageAlphaInfo.noneSkipLast.rawValue)!
    .draw(picture, in: CGRect(x: 0, y: 0, width: w, height: h))
func at(_ x: Double, _ y: Double) -> [Int] { let i = (Int(y * Double(h)) * w + Int(x * Double(w))) * 4; return dots[i..<i + 3].map(Int.init) }
let places = ["top": at(0.5, 0.03), "upper": at(0.5, 0.13), "middle": at(0.5, 0.5), "bottom": at(0.5, 0.97), "left": at(0.01, 0.5), "right": at(0.99, 0.5), "size": [w, h]]
print(String(data: try JSONSerialization.data(withJSONObject: places), encoding: .utf8)!)
