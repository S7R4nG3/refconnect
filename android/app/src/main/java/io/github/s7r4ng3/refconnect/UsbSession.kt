package io.github.s7r4ng3.refconnect

import android.content.Context
import android.hardware.usb.UsbDevice
import android.hardware.usb.UsbManager
import android.util.Log
import com.hoho.android.usbserial.driver.UsbSerialPort
import com.hoho.android.usbserial.util.SerialInputOutputManager
import io.github.s7r4ng3.refconnect.mobile.Engine
import java.io.IOException

/**
 * An open USB serial port, given to the Go engine as its [SerialPort]: the
 * engine writes through [write], and bytes read from the radio are passed to
 * [Engine.feed]. The engine closes it (via [close]) when the radio closes.
 */
class UsbSession private constructor(
    override val device: UsbDevice,
    private val port: UsbSerialPort,
    private val engine: Engine,
) : RadioSession, SerialInputOutputManager.Listener {

    private val io = SerialInputOutputManager(port, this)

    @Volatile
    private var closed = false

    /** Starts reading from the radio. */
    override fun start() = io.start()

    override fun write(data: ByteArray) {
        if (closed) throw IOException("port closed")
        port.write(data, WRITE_TIMEOUT_MS)
    }

    override fun close() {
        if (closed) return
        closed = true
        io.stop()
        try {
            port.close()
        } catch (e: IOException) {
            Log.w(TAG, "close: ${e.message}")
        }
    }

    override fun onNewData(data: ByteArray) {
        engine.feed(data)
    }

    override fun onRunError(e: Exception) {
        if (closed) return // our own close stopped the reader
        Log.w(TAG, "USB read failed: ${e.message}")
        engine.portGone()
    }

    companion object {
        private const val TAG = "RefConnect"
        private const val WRITE_TIMEOUT_MS = 1000

        // DV Gateway Terminal: 38400 baud 8N1 (internal/radio/serial.go);
        // MMDVM (TH-D75): 115200 (internal/radio/mmdvm.go).
        private const val BAUD = 38400
        private const val MMDVM_BAUD = 115200

        fun open(context: Context, rp: RadioPort, engine: Engine): UsbSession {
            val usb = context.getSystemService(UsbManager::class.java)
            val dev = rp.device ?: throw IOException("${rp.label} is not a USB port")
            val driver = UsbRadios.driver(dev) ?: throw IOException("no serial driver for ${rp.label}")
            val port = driver.ports.getOrNull(rp.portIndex) ?: throw IOException("${rp.label} is gone")
            val conn = usb.openDevice(dev) ?: throw IOException("can't open ${rp.label} (permission?)")
            try {
                port.open(conn)
                port.setParameters(if (rp.mmdvm) MMDVM_BAUD else BAUD, 8, UsbSerialPort.STOPBITS_1, UsbSerialPort.PARITY_NONE)
                // The desktop's serial library asserts DTR and RTS on open;
                // match it.
                port.setDTR(true)
                port.setRTS(true)
            } catch (e: Exception) {
                try {
                    port.close()
                } catch (ignored: IOException) {
                }
                conn.close()
                throw e
            }
            return UsbSession(dev, port, engine)
        }
    }
}
