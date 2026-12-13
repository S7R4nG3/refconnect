package io.github.s7r4ng3.refconnect

import android.content.Context
import android.hardware.usb.UsbDevice
import android.hardware.usb.UsbManager
import com.hoho.android.usbserial.driver.CdcAcmSerialDriver
import com.hoho.android.usbserial.driver.UsbSerialDriver
import com.hoho.android.usbserial.driver.UsbSerialProber

/**
 * One serial port of a USB device, or the debug serial bridge ([bridge] set,
 * no [device]), labelled for the port picker.
 */
data class RadioPort(
    val device: UsbDevice?,
    val portIndex: Int,
    val label: String,
    /** Higher = more likely the DV data port; the best is preselected. */
    val score: Int,
    /** A recognised radio's DV data port, or an unidentified Icom port. */
    val isRadio: Boolean,
    /** "host:port" of `cmd/serialbridge`, for the debug bridge entry. */
    val bridge: String? = null,
    /** The radio itself, for the status card: "Icom IC-705" (no port role). */
    val radioName: String = label,
) {
    val key: String get() = bridge?.let { "bridge:$it" } ?: "${device?.deviceName}#$portIndex"
}

/**
 * Finds USB serial ports, mirroring knownRadios in internal/radio/detect.go:
 * the IC-705 is a two-port CDC-ACM device whose second port (USB interface
 * 2) carries DV Gateway Terminal data; the first is CI-V.
 */
object UsbRadios {
    private const val ICOM_VID = 0x0C26

    private data class Known(val model: String, val roles: Map<Int, String> = emptyMap())

    private val known = mapOf(
        0x0036 to Known("IC-705", mapOf(0 to "CI-V", 1 to "DV data")),
        0x003A to Known("ID-52"),
        0x004C to Known("ID-52 PLUS"),
    )

    private val prober = UsbSerialProber(
        UsbSerialProber.getDefaultProbeTable().apply {
            known.keys.forEach { addProduct(ICOM_VID, it, CdcAcmSerialDriver::class.java) }
        },
    )

    fun list(context: Context): List<RadioPort> {
        val usb = context.getSystemService(UsbManager::class.java)
        return usb.deviceList.values.flatMap { dev -> ports(dev, driver(dev)) }
            .sortedByDescending { it.score }
    }

    /** The driver for [dev]; unknown Icom models are assumed to be CDC-ACM. */
    fun driver(dev: UsbDevice): UsbSerialDriver? =
        prober.probeDevice(dev) ?: if (dev.vendorId == ICOM_VID) CdcAcmSerialDriver(dev) else null

    private fun ports(dev: UsbDevice, driver: UsbSerialDriver?): List<RadioPort> {
        val n = driver?.ports?.size ?: return emptyList()
        val k = if (dev.vendorId == ICOM_VID) known[dev.productId] else null
        return (0 until n).map { i ->
            val suffix = if (n > 1) " · port ${i + 1}" else ""
            when {
                k != null && k.roles.isNotEmpty() -> {
                    val role = k.roles[i]
                    RadioPort(dev, i, "Icom ${k.model} · ${role ?: "port ${i + 1}"}",
                        if (role == "DV data") 70 else 10, role == "DV data", radioName = "Icom ${k.model}")
                }
                k != null -> RadioPort(dev, i, "Icom ${k.model}$suffix", 50, true, radioName = "Icom ${k.model}")
                dev.vendorId == ICOM_VID -> RadioPort(dev, i, "Icom radio$suffix", 30, true, radioName = "Icom radio")
                else -> {
                    val name = listOfNotNull(dev.manufacturerName, dev.productName)
                        .joinToString(" ").ifBlank { "USB serial %04X:%04X".format(dev.vendorId, dev.productId) }
                    RadioPort(dev, i, "$name$suffix", 5, false, radioName = name)
                }
            }
        }
    }
}
