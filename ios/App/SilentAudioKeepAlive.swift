import AVFoundation
import Foundation

/// Plays an in-memory silent PCM loop with `.mixWithOthers` so iOS keeps the local
/// MPStripe proxy alive in background without interrupting music, videos, or calls.
final class SilentAudioKeepAlive: ObservableObject {
    @Published var isEnabled: Bool {
        didSet {
            UserDefaults.standard.set(isEnabled, forKey: "mpstripe_bg_keepalive")
            isEnabled ? start() : stop()
        }
    }

    private var player: AVAudioPlayer?
    private var observer: NSObjectProtocol?

    init() {
        let saved = UserDefaults.standard.object(forKey: "mpstripe_bg_keepalive") as? Bool ?? true
        self.isEnabled = saved
        observer = NotificationCenter.default.addObserver(
            forName: AVAudioSession.interruptionNotification,
            object: nil,
            queue: .main
        ) { [weak self] note in
            self?.handleInterruption(note)
        }
        if saved { start() }
    }

    deinit {
        if let observer { NotificationCenter.default.removeObserver(observer) }
        stop()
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
        try? AVAudioSession.sharedInstance().setActive(false, options: .notifyOthersOnDeactivation)
    }

    private func handleInterruption(_ note: Notification) {
        guard let info = note.userInfo,
              let raw = info[AVAudioSessionInterruptionTypeKey] as? UInt,
              let type = AVAudioSession.InterruptionType(rawValue: raw) else { return }
        if type == .ended && isEnabled {
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.5) { [weak self] in
                self?.start()
            }
        }
    }

    private static func makeSilentWAV() -> Data {
        let sampleRate: UInt32 = 8000
        let dataSize: UInt32 = sampleRate // 1 second of 8-bit mono PCM silence
        let chunkSize: UInt32 = 36 + dataSize
        var wav = Data(capacity: Int(44 + dataSize))
        func appendLE(_ v: UInt32) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 4)) }
        func appendLE16(_ v: UInt16) { var x = v.littleEndian; wav.append(Data(bytes: &x, count: 2)) }
        wav.append(contentsOf: "RIFF".utf8); appendLE(chunkSize)
        wav.append(contentsOf: "WAVEfmt ".utf8); appendLE(16)
        appendLE16(1); appendLE16(1); appendLE(sampleRate); appendLE(sampleRate)
        appendLE16(1); appendLE16(8)
        wav.append(contentsOf: "data".utf8); appendLE(dataSize)
        wav.append(Data(repeating: 0x80, count: Int(dataSize)))
        return wav
    }
}
