import AVFoundation
import AVKit
import CoreMedia
import MPStripeCore
import SwiftUI
import UIKit

final class SampleBufferHostView: UIView {
    override class var layerClass: AnyClass { AVSampleBufferDisplayLayer.self }
    var displayLayer: AVSampleBufferDisplayLayer { layer as! AVSampleBufferDisplayLayer }
}

struct PiPPreviewView: UIViewRepresentable {
    let hostView: SampleBufferHostView
    func makeUIView(context: Context) -> SampleBufferHostView { hostView }
    func updateUIView(_ uiView: SampleBufferHostView, context: Context) {}
}

final class PiPKeepAlive: NSObject, ObservableObject,
                          AVPictureInPictureControllerDelegate,
                          AVPictureInPictureSampleBufferPlaybackDelegate {
    @Published var isEnabled: Bool {
        didSet {
            UserDefaults.standard.set(isEnabled, forKey: "mpstripe_pip_keepalive")
            pipController?.canStartPictureInPictureAutomaticallyFromInline = isEnabled
            if isEnabled { ensureStarted() } else { stopPiP() }
        }
    }
    @Published private(set) var isActive = false
    @Published private(set) var isPossible = false
    @Published private(set) var isSupported = AVPictureInPictureController.isPictureInPictureSupported()

    let hostView = SampleBufferHostView()
    private var pipController: AVPictureInPictureController?
    private var possibleObs: NSKeyValueObservation?
    private var frameTimer: Timer?

    override init() {
        let saved = UserDefaults.standard.object(forKey: "mpstripe_pip_keepalive") as? Bool ?? true
        self.isEnabled = saved
        super.init()
        hostView.backgroundColor = UIColor(red: 11/255, green: 17/255, blue: 32/255, alpha: 1)
        hostView.displayLayer.videoGravity = .resizeAspectFill
    }

    deinit {
        frameTimer?.invalidate()
        possibleObs?.invalidate()
    }

    func ensureStarted() {
        guard isSupported else { return }
        try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .moviePlayback, options: [.mixWithOthers])
        try? AVAudioSession.sharedInstance().setActive(true)
        pushFrame()
        if pipController == nil {
            let src = AVPictureInPictureController.ContentSource(
                sampleBufferDisplayLayer: hostView.displayLayer,
                playbackDelegate: self
            )
            let pip = AVPictureInPictureController(contentSource: src)
            pip.delegate = self
            pip.requiresLinearPlayback = true
            pip.canStartPictureInPictureAutomaticallyFromInline = isEnabled
            possibleObs = pip.observe(\.isPictureInPicturePossible, options: [.initial, .new]) { [weak self] _, ch in
                DispatchQueue.main.async { self?.isPossible = ch.newValue ?? false }
            }
            pipController = pip
        } else {
            pipController?.canStartPictureInPictureAutomaticallyFromInline = isEnabled
        }
        startFrameTimer()
    }

    func togglePiP() {
        ensureStarted()
        guard let pip = pipController else { return }
        if pip.isPictureInPictureActive {
            pip.stopPictureInPicture()
        } else if pip.isPictureInPicturePossible {
            pip.startPictureInPicture()
        }
    }

    func stopPiP() {
        frameTimer?.invalidate()
        frameTimer = nil
        if pipController?.isPictureInPictureActive == true {
            pipController?.stopPictureInPicture()
        }
    }

    private func startFrameTimer() {
        if frameTimer != nil { return }
        let t = Timer(timeInterval: 2.0, repeats: true) { [weak self] _ in self?.pushFrame() }
        RunLoop.main.add(t, forMode: .common)
        frameTimer = t
    }

    private func pushFrame() {
        let layer = hostView.displayLayer
        if layer.status == .failed { layer.flush() }
        let summary = MobileDashboardSummary()
        let ok = !summary.contains("待启动") && !summary.contains("启动中")
        if let sb = PiPFrameRenderer.makeSampleBuffer(summary: summary, active: ok) {
            layer.enqueue(sb)
        }
    }

    func pictureInPictureControllerDidStartPictureInPicture(_ c: AVPictureInPictureController) {
        DispatchQueue.main.async { self.isActive = true }
    }
    func pictureInPictureControllerDidStopPictureInPicture(_ c: AVPictureInPictureController) {
        DispatchQueue.main.async { self.isActive = false }
    }
    func pictureInPictureController(_ c: AVPictureInPictureController, failedToStartPictureInPictureWithError e: Error) {
        DispatchQueue.main.async { self.isActive = false }
    }
    func pictureInPictureController(_ c: AVPictureInPictureController, setPlaying playing: Bool) {}
    func pictureInPictureControllerTimeRangeForPlayback(_ c: AVPictureInPictureController) -> CMTimeRange {
        CMTimeRange(start: .zero, duration: .positiveInfinity)
    }
    func pictureInPictureControllerIsPlaybackPaused(_ c: AVPictureInPictureController) -> Bool { false }
    func pictureInPictureController(_ c: AVPictureInPictureController, didTransitionToRenderSize s: CMVideoDimensions) {}
    func pictureInPictureController(_ c: AVPictureInPictureController, skipByInterval i: CMTime, completion: @escaping () -> Void) {
        completion()
    }
}
