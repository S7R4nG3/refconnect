package io.github.s7r4ng3.refconnect

import android.hardware.usb.UsbDevice
import android.util.Log
import io.github.s7r4ng3.refconnect.mobile.Engine
import io.github.s7r4ng3.refconnect.mobile.SerialPort
import java.io.IOException
import java.io.OutputStream
import java.net.InetSocketAddress
import java.net.Socket
import kotlin.concurrent.thread

/** An open radio port handed to the Go engine: USB, or the debug serial bridge. */
interface RadioSession : SerialPort {
    /** The USB device behind the session; null for the bridge. */
    val device: UsbDevice?

    /** Starts passing the radio's bytes to the engine. */
    fun start()
}

/**
 * Debug builds only: a radio on the development machine's serial port,
 * shared over TCP by `go run ./cmd/serialbridge` (the emulator can't use the
 * host's USB devices). The bytes are the radio's own, so the engine runs the
 * DV Gateway Terminal protocol exactly as it does over USB.
 */
class BridgeSession private constructor(
    private val socket: Socket,
    private val engine: Engine,
) : RadioSession {
    override val device: UsbDevice? = null

    private val out: OutputStream = socket.getOutputStream()

    @Volatile
    private var closed = false

    override fun start() {
        thread(name = "serial-bridge-rx", isDaemon = true) {
            val buf = ByteArray(4096)
            val input = socket.getInputStream()
            try {
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    if (n > 0) engine.feed(buf.copyOf(n))
                }
            } catch (e: IOException) {
                if (!closed) Log.w(TAG, "bridge read failed: ${e.message}")
            }
            // The bridge went away (stopped, or the radio's port closed).
            if (!closed) engine.portGone()
        }
    }

    override fun write(data: ByteArray) {
        if (closed) throw IOException("bridge closed")
        synchronized(out) { out.write(data) }
    }

    override fun close() {
        if (closed) return
        closed = true
        try {
            socket.close()
        } catch (e: IOException) {
            Log.w(TAG, "close: ${e.message}")
        }
    }

    companion object {
        private const val TAG = "RefConnect"
        private const val CONNECT_TIMEOUT_MS = 3000

        /**
         * The bridge's port-picker entries (an Icom radio, or a TH-D75 bridged
         * with `-baud 115200`); none in release builds.
         */
        fun ports(): List<RadioPort> {
            val addr = BuildConfig.SERIAL_BRIDGE
            if (addr.isEmpty()) return emptyList()
            // The bridge doesn't say which radio it has.
            return listOf(
                RadioPort(null, 0, "Serial bridge $addr", score = 1, isRadio = false, bridge = addr,
                    radioName = "Radio via serial bridge"),
                RadioPort(null, 0, "Serial bridge $addr · TH-D75 (MMDVM)", score = 0, isRadio = false, bridge = addr,
                    radioName = "TH-D75 via serial bridge", mmdvm = true),
            )
        }

        /** Connects to the bridge at "host:port". Blocks: not on the main thread. */
        fun open(addr: String, engine: Engine): BridgeSession {
            val host = addr.substringBeforeLast(':')
            val port = addr.substringAfterLast(':').toIntOrNull() ?: throw IOException("bad bridge address $addr")
            val s = Socket()
            try {
                s.tcpNoDelay = true
                s.connect(InetSocketAddress(host, port), CONNECT_TIMEOUT_MS)
            } catch (e: IOException) {
                s.close()
                throw IOException(
                    "can't reach the serial bridge at $addr (${e.message}). " +
                        "Is `go run ./cmd/serialbridge` running on the computer?",
                )
            }
            return BridgeSession(s, engine)
        }
    }
}
