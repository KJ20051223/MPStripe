import AVFoundation
import Foundation
import UIKit

/// Plays an in-memory 16kHz 16-bit silent PCM loop with `.mixWithOthers` so iOS keeps the
/// in-process MPStripe core alive in background without interrupting music, videos, or calls.
final class SilentAudioKeepAlive: ObservableObject {
    @Published var isEnabled: Bool {
        didSet {
            UserDefaults.standard.set(isEnabled, forKey: "mpstripe_bg_keepalive")
            isEnabled ? start() : stop()
        }
    }
    @Published private(set) var isPlaying = false
    @Published private(set) var lastError = ""

    private var player: AVAudioPlayer?
    private var watchdog: Timer?
    private var obsInt: NSObjectProtocol?
    private var obsReset: NSObjectProtocol?
    private var obsRoute: NSObjectProtocol?
    private var bgTask: UIBackgroundTaskIdentifier = .invalid

    init() {
        let saved = UserDefaults.standard.object(forKey: "mpstripe_bg_keepalive") as? Bool ?? true
        self.isEnabled = saved
        obsInt = NotificationCenter.default.addObserver(
            forName: AVAudioSession.interruptionNotification,
            object: nil, queue: .main
        ) { [weak self] note in self?.handleInterruption(note) }
        obsReset = NotificationCenter.default.addObserver(
            forName: AVAudioSession.mediaServicesWereResetNotification,
            object: nil, queue: .main
        ) { [weak self] _ in self?.player = nil; self?.ensurePlaying() }
        obsRoute = NotificationCenter.default.addObserver(
            forName: AVAudioSession.routeChangeNotification,
            object: nil, queue: .main
        ) { [weak self] _ in
            guard let self, self.isEnabled else { return }
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.3) { self.ensurePlaying() }
        }
        startWatchdog()
        if saved { start() }
    }

    deinit {
        watchdog?.invalidate()
        if let obsInt { NotificationCenter.default.removeObserver(obsInt) }
        if let obsReset { NotificationCenter.default.removeObserver(obsReset) }
        if let obsRoute { NotificationCenter.default.removeObserver(obsRoute) }
        stop()
    }

    private func startWatchdog() {
        watchdog?.invalidate()
        let t = Timer(timeInterval: 20.0, repeats: true) { [weak self] _ in
            guard let self, self.isEnabled else { return }
            if self.player?.isPlaying != true {
                self.start()
            }
        }
        RunLoop.main.add(t, forMode: .common)
        watchdog = t
    }

    func ensurePlaying() {
        guard isEnabled else { return }
        if player?.isPlaying == true { return }
        start()
    }

    func beginBackgroundTransition() {
        guard isEnabled else { return }
        ensurePlaying()
        if bgTask == .invalid {
            bgTask = UIApplication.shared.beginBackgroundTask(withName: "MPStripeKeepAlive") { [weak self] in
                self?.endBackgroundTransition()
            }
            DispatchQueue.main.asyncAfter(deadline: .now() + 4.0) { [weak self] in
                self?.endBackgroundTransition()
            }
        }
    }

    private func endBackgroundTransition() {
        if bgTask != .invalid {
            UIApplication.shared.endBackgroundTask(bgTask)
            bgTask = .invalid
        }
    }

    func start() {
        guard isEnabled else { return }
        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.playback, mode: .default, options: [.mixWithOthers])
            try session.setActive(true)
            if player == nil {
                player = try AVAudioPlayer(data: Self.makeSilentWAV(), fileTypeHint: AVFileType.wav.rawValue)
                player?.numberOfLoops = -1
                player?.volume = 0.01
                player?.prepareToPlay()
            }
            if player?.isPlaying == false {
                _ = player?.play()
            }
            isPlaying = (player?.isPlaying == true)
            lastError = isPlaying ? "" : "AVAudioPlayer failed to start"
        } catch {
            isPlaying = false
            lastError = error.localizedDescription
        }
    }

    func stop() {
        player?.stop()
        player = nil
        isPlaying = false
        lastError = ""
        endBackgroundTransition()
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    private func handleInterruption(_ note: Notification) {
        guard let info = note.userInfo,
              let raw = info[AVAudioSessionInterruptionTypeKey] as? UInt,
              let type = AVAudioSession.InterruptionType(rawValue: raw) else { return }
        if type == .began {
            isPlaying = false
        } else if type == .ended && isEnabled {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in self?.start() }
        }
    }

    private static func makeSilentWAV() -> Data {
        let sampleRate: UInt32 = 16000
        let channels: UInt16 = 1
        let bitsPerSample: UInt16 = 16
        let byteRate = sampleRate * UInt32(channels) * UInt32(bitsPerSample / 8)
        let blockAlign = channels * (bitsPerSample / 8)
        let dataSize: UInt32 = byteRate * 4 // 4s of 16-bit 16kHz mono PCM silence (~128KB)
        var wav = Data(capacity: Int(44 + dataSize))
        func le32(_ v: UInt32) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 4)) }
        func le16(_ v: UInt16) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 2)) }
        wav.append(contentsOf: "RIFF".utf8); le32(36 + dataSize)
        wav.append(contentsOf: "WAVEfmt ".utf8); le32(16)
        le16(1); le16(channels); le32(sampleRate); le32(byteRate)
        le16(blockAlign); le16(bitsPerSample)
        wav.append(contentsOf: "data".utf8); le32(dataSize)
        // 1-LSB (-90 dBFS) sub-audible dither prevents iOS mediaserverd from suspending all-zero silence.
        var pcm = Data(count: Int(dataSize))
        pcm.withUnsafeMutableBytes { raw in
            let samples = raw.bindMemory(to: Int16.self)
            for i in stride(from: 0, to: samples.count, by: 64) {
                samples[i] = (i & 64) == 0 ? 1 : -1
            }
        }
        wav.append(pcm)
        return wav
    }
}
