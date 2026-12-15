package io.github.s7r4ng3.refconnect

import android.Manifest
import android.annotation.SuppressLint
import android.bluetooth.BluetoothDevice
import android.bluetooth.BluetoothManager
import android.bluetooth.BluetoothSocket
import android.content.Context
import android.content.pm.PackageManager
import android.hardware.usb.UsbDevice
import android.os.Build
import android.util.Log
import io.github.s7r4ng3.refconnect.mobile.Engine
import java.io.IOException
import java.io.OutputStream
import java.util.UUID
import kotlin.concurrent.thread

/**
 * Paired Bluetooth radios. The Kenwood TH-D75 is the only radio supported
 * over Bluetooth (Classic, Serial Port Profile), so only devices named like
 * one are listed, as the desktop does on Linux (internal/radio/detect.go).
 * Pairing happens in Android's Bluetooth settings, so no scan permission is
 * needed.
 */
object BluetoothRadios {
    /** Whether we may list and connect to paired devices (Android 12+ asks). */
    fun allowed(context: Context): Boolean =
        Build.VERSION.SDK_INT < Build.VERSION_CODES.S ||
            context.checkSelfPermission(Manifest.permission.BLUETOOTH_CONNECT) == PackageManager.PERMISSION_GRANTED

    /** Whether the phone has Bluetooth at all. */
    fun available(context: Context): Boolean =
        context.getSystemService(BluetoothManager::class.java)?.adapter != null

    @SuppressLint("MissingPermission") // checked by allowed()
    fun list(context: Context): List<RadioPort> {
        if (!allowed(context)) return emptyList()
        val adapter = context.getSystemService(BluetoothManager::class.java)?.adapter ?: return emptyList()
        if (!adapter.isEnabled) return emptyList()
        return adapter.bondedDevices.orEmpty()
            .filter { it.name?.startsWith("TH-D75") == true }
            .sortedBy { it.name }
            .map { dev ->
                val label = if (dev.name == "TH-D75") "Kenwood TH-D75 · Bluetooth" else "Kenwood ${dev.name} · Bluetooth"
                RadioPort(null, 0, label, score = 60, isRadio = true, radioName = "Kenwood TH-D75", bt = dev, mmdvm = true)
            }
    }
}

/**
 * An RFCOMM (Serial Port Profile) socket to a paired TH-D75 in Reflector
 * TERM mode with its DV Gateway interface set to Bluetooth. Like the serial
 * bridge, the engine writes through [write] and a reader thread passes the
 * radio's bytes to [Engine.feed]; a dropped link calls [Engine.portGone].
 */
class BluetoothSession private constructor(
    private val socket: BluetoothSocket,
    private val engine: Engine,
) : RadioSession {
    override val device: UsbDevice? = null

    private val out: OutputStream = socket.outputStream

    @Volatile
    private var closed = false

    override fun start() {
        thread(name = "bluetooth-rx", isDaemon = true) {
            val buf = ByteArray(1024)
            val input = socket.inputStream
            try {
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    if (n > 0) engine.feed(buf.copyOf(n))
                }
            } catch (e: IOException) {
                if (!closed) Log.w(TAG, "Bluetooth read failed: ${e.message}")
            }
            // Out of range, radio off, or Bluetooth turned off.
            if (!closed) engine.portGone()
        }
    }

    override fun write(data: ByteArray) {
        if (closed) throw IOException("Bluetooth closed")
        synchronized(out) {
            out.write(data)
            out.flush()
        }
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

        /** The Serial Port Profile service class. */
        private val SPP: UUID = UUID.fromString("00001101-0000-1000-8000-00805F9B34FB")

        /** Connects to [dev]. Blocks for up to several seconds: not on the main thread. */
        @SuppressLint("MissingPermission") // the port list is only filled with permission
        fun open(dev: BluetoothDevice, engine: Engine): BluetoothSession {
            val s = dev.createRfcommSocketToServiceRecord(SPP)
            try {
                s.connect()
            } catch (e: IOException) {
                try {
                    s.close()
                } catch (ignored: IOException) {
                }
                throw IOException(
                    "can't connect to ${dev.name} over Bluetooth (${e.message}). " +
                        "Is the radio on, in range, and in Reflector TERM mode with Menu 985 set to Bluetooth?",
                )
            }
            return BluetoothSession(s, engine)
        }
    }
}
