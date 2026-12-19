import AVFoundation
import Foundation
import UIKit

/// Plays an in-memory 44.1kHz silent PCM loop with `.mixWithOthers` so iOS keeps the
/// in-process MPStripe core alive in background without interrupting music, videos, or calls.
final class SilentAudioKeepAlive: ObservableObject {
    @Published var isEnabled: Bool {
        didSet {
            UserDefaults.standard.set(isEnabled, forKey: "mpstripe_bg_keepalive")
            isEnabled ? start() : stop()
        }
    }

    private var player: AVAudioPlayer?
    private var obsInt: NSObjectProtocol?
    private var obsReset: NSObjectProtocol?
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
        if saved { start() }
    }

    deinit {
        if let obsInt { NotificationCenter.default.removeObserver(obsInt) }
        if let obsReset { NotificationCenter.default.removeObserver(obsReset) }
        stop()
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
                player = try AVAudioPlayer(data: Self.makeSilentWAV())
                player?.numberOfLoops = -1
                player?.volume = 0.01
                player?.prepareToPlay()
            }
            if player?.isPlaying == false { player?.play() }
        } catch {}
    }

    func stop() {
        player?.stop()
        player = nil
        endBackgroundTransition()
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    private func handleInterruption(_ note: Notification) {
        guard let info = note.userInfo,
              let raw = info[AVAudioSessionInterruptionTypeKey] as? UInt,
              let type = AVAudioSession.InterruptionType(rawValue: raw) else { return }
        if type == .ended && isEnabled {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in self?.start() }
        }
    }

    private static func makeSilentWAV() -> Data {
        let sampleRate: UInt32 = 8000
        let dataSize: UInt32 = sampleRate * 10 // 10s of ultra-low-power 8-bit mono PCM silence (~80KB)
        var wav = Data(capacity: Int(44 + dataSize))
        func le32(_ v: UInt32) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 4)) }
        func le16(_ v: UInt16) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 2)) }
        wav.append(contentsOf: "RIFF".utf8); le32(36 + dataSize)
        wav.append(contentsOf: "WAVEfmt ".utf8); le32(16)
        le16(1); le16(1); le32(sampleRate); le32(sampleRate)
        le16(1); le16(8)
        wav.append(contentsOf: "data".utf8); le32(dataSize)
        wav.append(Data(repeating: 0x80, count: Int(dataSize)))
        return wav
    }
}
