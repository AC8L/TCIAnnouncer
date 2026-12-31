#if os(iOS)
import AVFoundation
import Combine

/// Keeps iOS from suspending the app, by playing silence that mixes with other audio.
@MainActor
final class BackgroundKeepAlive: ObservableObject {
    /// Why the app cannot stay awake, or nil.
    @Published private(set) var failure: String?

    private var isWanted = false
    private var engine: AVAudioEngine?
    private var observers: Set<AnyCancellable> = []

    init() {
        let center = NotificationCenter.default
        center.publisher(for: AVAudioSession.interruptionNotification)
            .receive(on: DispatchQueue.main)
            .sink { [weak self] notification in
                let type = notification.userInfo?[AVAudioSessionInterruptionTypeKey] as? UInt
                if type == AVAudioSession.InterruptionType.ended.rawValue {
                    self?.restart()
                }
            }
            .store(in: &observers)
        // An engine also stops when the audio route changes or the audio service restarts.
        center.publisher(for: .AVAudioEngineConfigurationChange)
            .merge(with: center.publisher(for: AVAudioSession.mediaServicesWereResetNotification))
            .receive(on: DispatchQueue.main)
            .sink { [weak self] _ in self?.restart() }
            .store(in: &observers)
    }

    /// Starts or stops the silence. Asked again while it should play, it starts
    /// it again if it has stopped.
    func setWanted(_ wanted: Bool) {
        isWanted = wanted
        if wanted {
            if engine?.isRunning != true { start() }
        } else {
            stop()
        }
    }

    private func restart() {
        guard isWanted, engine?.isRunning != true else { return }
        start()
    }

    private func start() {
        engine?.stop()
        engine = nil
        do {
            let session = AVAudioSession.sharedInstance()
            try session.setCategory(.playback, options: .mixWithOthers)
            try session.setActive(true)
            engine = try playSilence()
            failure = nil
        } catch {
            failure = "The app cannot stay awake in the background: \(error.localizedDescription)"
        }
    }

    private func stop() {
        failure = nil
        guard let engine else { return }
        engine.stop()
        self.engine = nil
        try? AVAudioSession.sharedInstance().setActive(false)
    }

    private func playSilence() throws -> AVAudioEngine {
        let engine = AVAudioEngine()
        let player = AVAudioPlayerNode()
        guard let format = AVAudioFormat(standardFormatWithSampleRate: 44_100, channels: 1),
              let buffer = AVAudioPCMBuffer(pcmFormat: format, frameCapacity: 44_100)
        else { throw CocoaError(.featureUnsupported) }
        buffer.frameLength = buffer.frameCapacity
        if let samples = buffer.floatChannelData?[0] {
            samples.update(repeating: 0, count: Int(buffer.frameLength))
        }
        engine.attach(player)
        engine.connect(player, to: engine.mainMixerNode, format: format)
        try engine.start()
        player.scheduleBuffer(buffer, at: nil, options: .loops)
        player.play()
        return engine
    }
}
#endif
