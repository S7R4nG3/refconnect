package io.github.s7r4ng3.refconnect

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.hardware.usb.UsbDevice
import android.hardware.usb.UsbManager
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.util.Log
import androidx.core.content.ContextCompat
import io.github.s7r4ng3.refconnect.mobile.Engine
import io.github.s7r4ng3.refconnect.mobile.LinkConfig
import io.github.s7r4ng3.refconnect.mobile.Listener
import io.github.s7r4ng3.refconnect.mobile.Mobile
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import org.json.JSONArray
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone
import kotlin.concurrent.thread

data class LinkUi(val state: Int = Mobile.LinkDisconnected, val text: String = "Disconnected")
data class RadioUi(val state: Int = Mobile.RadioClosed, val text: String = "Radio closed")
data class Activity(val rx: Boolean = false, val tx: Boolean = false)
data class HeardRow(
    val time: String,
    val call: String,
    val target: String,
    val message: String,
    val net: Boolean,
    val active: Boolean,
)

/**
 * Process-wide owner of the Go engine and the state the UI shows. A session
 * runs from Connect (radio opened, link started, [LinkService] in the
 * foreground) until Disconnect, like the desktop app's linkActive.
 */
@SuppressLint("StaticFieldLeak") // holds the application context only
object Core : Listener {
    private const val TAG = "RefConnect"
    private const val ACTION_USB_PERMISSION = "io.github.s7r4ng3.refconnect.USB_PERMISSION"
    private const val LOG_MAX = 500

    private lateinit var app: Context
    private lateinit var engine: Engine
    @Volatile
    private var session: RadioSession? = null
    private var pendingConnect: (() -> Unit)? = null
    private val main = Handler(Looper.getMainLooper())

    // Whether this session's link has come up. The engine gives up if the
    // first attempt fails; the session then ends so the form comes back.
    @Volatile private var everLinked = false

    // The open radio's name, shown in place of the engine's "Radio answering".
    @Volatile private var radioName: String? = null

    private val _link = MutableStateFlow(LinkUi())
    private val _radio = MutableStateFlow(RadioUi())
    private val _activity = MutableStateFlow(Activity())
    private val _heard = MutableStateFlow<List<HeardRow>>(emptyList())
    private val _log = MutableStateFlow<List<String>>(emptyList())
    private val _ports = MutableStateFlow<List<RadioPort>>(emptyList())
    private val _active = MutableStateFlow(false)

    val link: StateFlow<LinkUi> = _link.asStateFlow()
    val radio: StateFlow<RadioUi> = _radio.asStateFlow()
    val activity: StateFlow<Activity> = _activity.asStateFlow()
    val heard: StateFlow<List<HeardRow>> = _heard.asStateFlow()
    val log: StateFlow<List<String>> = _log.asStateFlow()
    val ports: StateFlow<List<RadioPort>> = _ports.asStateFlow()

    /** True from Connect until Disconnect. */
    val active: StateFlow<Boolean> = _active.asStateFlow()

    private val timeFmt = SimpleDateFormat("HH:mm:ss", Locale.US)

    fun init(context: Context) {
        app = context.applicationContext
        // Go on Android starts in UTC; give it the phone's zone (Last Heard times).
        val tz = TimeZone.getDefault()
        Mobile.setTimeZone(tz.id, tz.getOffset(System.currentTimeMillis()) / 1000)
        engine = Mobile.newEngine(this)
        val filter = IntentFilter().apply {
            addAction(ACTION_USB_PERMISSION)
            addAction(UsbManager.ACTION_USB_DEVICE_ATTACHED)
            addAction(UsbManager.ACTION_USB_DEVICE_DETACHED)
        }
        ContextCompat.registerReceiver(app, usbReceiver, filter, ContextCompat.RECEIVER_NOT_EXPORTED)
        refreshPorts()
    }

    fun refreshPorts() {
        _ports.value = UsbRadios.list(app) + listOfNotNull(BridgeSession.port())
    }

    /**
     * Opens the radio on [port] (asking for USB permission first if needed)
     * and links to [cfg]. With no port the link comes up without a radio.
     */
    fun connect(port: RadioPort?, cfg: LinkConfig) {
        if (_active.value) return
        try {
            cfg.check() // before asking for the radio or starting the service
        } catch (e: Exception) {
            appendLog("Can't connect: ${e.message}")
            _link.value = LinkUi(Mobile.LinkError, "Error: ${e.message}")
            return
        }
        val usb = app.getSystemService(UsbManager::class.java)
        val dev = port?.device
        if (dev != null && !usb.hasPermission(dev)) {
            pendingConnect = { connect(port, cfg) }
            val intent = Intent(ACTION_USB_PERMISSION).setPackage(app.packageName)
            // FLAG_MUTABLE: the system adds the device and grant extras.
            val flags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
            usb.requestPermission(dev, PendingIntent.getBroadcast(app, 0, intent, flags))
            appendLog("Asking for permission to use ${port.label}…")
            return
        }

        everLinked = false
        _active.value = true
        LinkService.start(app)
        if (port?.bridge != null) {
            // Opening the bridge is network I/O: not on the main thread.
            thread(name = "connect") { startSession(port, cfg) }
        } else {
            startSession(port, cfg)
        }
    }

    private fun startSession(port: RadioPort?, cfg: LinkConfig) {
        if (port == null) {
            appendLog("No radio selected — linking without a radio.")
        } else if (!openRadio(port)) {
            _active.value = false
            LinkService.stop(app)
            return
        }
        if (!_active.value) { // Disconnect while the bridge was connecting
            closeRadio()
            return
        }
        try {
            engine.connect(cfg)
        } catch (e: Exception) {
            appendLog("Connect failed: ${e.message}")
            _link.value = LinkUi(Mobile.LinkError, "Error: ${e.message}")
            disconnect()
        }
    }

    fun disconnect() {
        pendingConnect = null
        engine.disconnect()
        closeRadio()
        _active.value = false
        LinkService.stop(app)
    }

    private fun openRadio(port: RadioPort): Boolean {
        val s = try {
            port.bridge?.let { BridgeSession.open(it, engine) } ?: UsbSession.open(app, port, engine)
        } catch (e: Exception) {
            appendLog("Radio open error: ${e.message}")
            return false
        }
        radioName = port.radioName // before the engine can report it answering
        try {
            engine.openRadio(s, port.label)
        } catch (e: Exception) {
            s.close()
            appendLog("Radio open error: ${e.message}")
            return false
        }
        s.start() // feed the engine only once it has the radio
        session = s
        return true
    }

    private fun closeRadio() {
        engine.closeRadio() // closes the session through SerialPort.close
        session = null
    }

    private val usbReceiver = object : BroadcastReceiver() {
        override fun onReceive(context: Context, intent: Intent) {
            when (intent.action) {
                ACTION_USB_PERMISSION -> {
                    val granted = intent.getBooleanExtra(UsbManager.EXTRA_PERMISSION_GRANTED, false)
                    val next = pendingConnect
                    pendingConnect = null
                    if (granted) {
                        next?.invoke()
                    } else {
                        appendLog("USB permission denied — RefConnect can't use the radio.")
                    }
                }
                UsbManager.ACTION_USB_DEVICE_ATTACHED -> radioAttached()
                UsbManager.ACTION_USB_DEVICE_DETACHED -> {
                    val dev = usbDevice(intent)
                    if (dev != null && session?.device?.deviceName == dev.deviceName) {
                        engine.portGone()
                        session = null
                    }
                    refreshPorts()
                }
            }
        }
    }

    /**
     * A USB device was plugged in. During a session that lost its radio,
     * reopen the best radio port if we may use it (accepting the "Open
     * RefConnect?" prompt grants that).
     */
    fun radioAttached() {
        refreshPorts()
        if (!_active.value || session != null) return
        val usb = app.getSystemService(UsbManager::class.java)
        val port = _ports.value.firstOrNull { p -> p.isRadio && p.device?.let { usb.hasPermission(it) } == true } ?: return
        appendLog("Radio plugged back in — reopening ${port.label}.")
        openRadio(port)
    }

    private fun usbDevice(intent: Intent): UsbDevice? =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            intent.getParcelableExtra(UsbManager.EXTRA_DEVICE, UsbDevice::class.java)
        } else {
            @Suppress("DEPRECATION")
            intent.getParcelableExtra(UsbManager.EXTRA_DEVICE)
        }

    private fun appendLog(line: String) {
        Log.i(TAG, line)
        val stamped = "${synchronized(timeFmt) { timeFmt.format(Date()) }}  $line"
        _log.update { (listOf(stamped) + it).take(LOG_MAX) }
    }

    // --- mobile.Listener: called on Go goroutines, must not block. ---

    override fun onLog(line: String) = appendLog(line)

    override fun onLinkState(state: Int, text: String) {
        _link.value = LinkUi(state, text)
        if (_active.value) LinkService.update(app, text)
        if (state == Mobile.LinkConnected) everLinked = true
        if (state == Mobile.LinkError && !everLinked) {
            // Never linked: end the session (the error stays on show).
            main.post { if (_active.value && !everLinked) disconnect() }
        }
    }

    override fun onRadioState(state: Int, text: String) {
        val name = radioName
        _radio.value = RadioUi(state, if (state == Mobile.RadioAnswering && name != null) name else text)
    }

    override fun onActivity(rx: Boolean, tx: Boolean) {
        _activity.value = Activity(rx, tx)
    }

    override fun onHeard(rowsJSON: String) {
        val arr = JSONArray(rowsJSON)
        _heard.value = List(arr.length()) { i ->
            val o = arr.getJSONObject(i)
            HeardRow(
                time = o.optString("time"),
                call = o.optString("call"),
                target = o.optString("target"),
                message = o.optString("message"),
                net = o.optBoolean("net"),
                active = o.optBoolean("active"),
            )
        }
    }
}
