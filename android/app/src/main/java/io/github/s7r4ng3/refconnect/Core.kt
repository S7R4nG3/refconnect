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
import org.json.JSONObject
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.TimeZone
import kotlin.concurrent.thread

data class LinkUi(val state: Int = Mobile.LinkDisconnected, val text: String = "Disconnected")
/** [hint] says how to put the radio in gateway mode, when it isn't answering. */
data class RadioUi(val state: Int = Mobile.RadioClosed, val text: String = "Radio closed", val hint: String? = null)
data class Activity(val rx: Boolean = false, val tx: Boolean = false)
data class HeardRow(
    val time: String,
    val call: String,
    val target: String,
    val message: String,
    val net: Boolean,
    val active: Boolean,
)

/** A Radio Check's progress, from the button's tap to the end of playback. */
enum class CheckState { Idle, Opening, Armed, Recording, Playing }

/** One bar of the loss graph: 10 s of packets. [quality] is 0 with none expected. */
data class LossBin(val expected: Int, val lost: Int, val quality: Int, val sparse: Boolean) {
    val loss: Float get() = if (expected == 0) 0f else lost.toFloat() / expected
}

/**
 * The link quality indicator: [quality] 0 (no link: hidden) or 1 good to 4
 * bad, the numbers behind it, and the last 5 minutes' loss, oldest first.
 */
data class LinkStatsUi(
    val quality: Int = 0,
    val label: String = "",
    val summary: String = "",
    val history: List<LossBin> = emptyList(),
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
    private const val REOPEN_DELAY_MS = 3000L

    private lateinit var app: Context
    private lateinit var engine: Engine
    @Volatile
    private var session: RadioSession? = null
    // What to do once the user grants USB permission: connect, or a Radio Check.
    private var pendingUsb: (() -> Unit)? = null
    private val main = Handler(Looper.getMainLooper())

    // Whether this session's link has come up. The engine gives up if the
    // first attempt fails; the session then ends so the form comes back.
    @Volatile private var everLinked = false

    // The open radio's name, shown in place of the engine's "Radio answering".
    @Volatile private var radioName: String? = null

    // The session's radio port, reopened when its link is lost. Set on the
    // main thread.
    @Volatile private var sessionPort: RadioPort? = null
    private var opening = false // a reopen is in progress
    private var reopenAttempts = 0
    private val reopenRunnable = Runnable { tryReopen() }

    // The radio has stopped answering polls (and hasn't answered since).
    @Volatile private var silent = false

    // The radio is open for a Radio Check (no link), and closes when it ends.
    @Volatile private var checkSession = false

    private val _link = MutableStateFlow(LinkUi())
    private val _radio = MutableStateFlow(RadioUi())
    private val _activity = MutableStateFlow(Activity())
    private val _heard = MutableStateFlow<List<HeardRow>>(emptyList())
    private val _linkStats = MutableStateFlow(LinkStatsUi())
    private val _check = MutableStateFlow(CheckState.Idle)
    private val _log = MutableStateFlow<List<String>>(emptyList())
    private val _ports = MutableStateFlow<List<RadioPort>>(emptyList())
    private val _btAllowed = MutableStateFlow(true)
    private val _active = MutableStateFlow(false)

    val link: StateFlow<LinkUi> = _link.asStateFlow()
    val radio: StateFlow<RadioUi> = _radio.asStateFlow()
    val activity: StateFlow<Activity> = _activity.asStateFlow()
    val heard: StateFlow<List<HeardRow>> = _heard.asStateFlow()
    val linkStats: StateFlow<LinkStatsUi> = _linkStats.asStateFlow()

    /** The Radio Check in progress; Connect waits until it is Idle. */
    val check: StateFlow<CheckState> = _check.asStateFlow()
    val log: StateFlow<List<String>> = _log.asStateFlow()
    val ports: StateFlow<List<RadioPort>> = _ports.asStateFlow()

    /** False when Android 12+ hasn't let us see paired Bluetooth devices yet. */
    val btAllowed: StateFlow<Boolean> = _btAllowed.asStateFlow()

    /** True from Connect until Disconnect. */
    val active: StateFlow<Boolean> = _active.asStateFlow()

    private val timeFmt = SimpleDateFormat("HH:mm:ss", Locale.US)

    fun init(context: Context) {
        app = context.applicationContext
        // Go on Android starts in UTC; give it the phone's zone (Last Heard times).
        val tz = TimeZone.getDefault()
        Mobile.setTimeZone(tz.id, tz.getOffset(System.currentTimeMillis()) / 1000)
        // After setTimeZone, so file names and line times are local.
        try {
            Mobile.startLogFile(LogExport.dir(app).path)
            Mobile.appLog(
                "RefConnect ${BuildConfig.VERSION_NAME} on Android ${Build.VERSION.RELEASE}, " +
                    "${Build.MANUFACTURER} ${Build.MODEL}",
            )
        } catch (e: Exception) {
            Log.w(TAG, "log file: ${e.message}")
        }
        Mobile.setDebugLog(Settings(app).loadDebugLog())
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
        _btAllowed.value = BluetoothRadios.allowed(app) || !BluetoothRadios.available(app)
        _ports.value = (UsbRadios.list(app) + BluetoothRadios.list(app)).sortedByDescending { it.score } +
            BridgeSession.ports()
    }

    /**
     * Opens the radio on [port] (asking for USB permission first if needed)
     * and links to [cfg]. With no port the link comes up without a radio.
     */
    fun connect(port: RadioPort?, cfg: LinkConfig) {
        if (_active.value) return
        if (_check.value != CheckState.Idle) {
            appendLog("Finish or cancel the Radio Check before connecting.")
            return
        }
        if (opening) {
            appendLog("Still closing the last radio connection — try again in a moment.")
            return
        }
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
            pendingUsb = { connect(port, cfg) }
            val intent = Intent(ACTION_USB_PERMISSION).setPackage(app.packageName)
            // FLAG_MUTABLE: the system adds the device and grant extras.
            val flags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
            usb.requestPermission(dev, PendingIntent.getBroadcast(app, 0, intent, flags))
            appendLog("Asking for permission to use ${port.label}…")
            return
        }

        everLinked = false
        silent = false
        sessionPort = port
        reopenAttempts = 0
        _active.value = true
        LinkService.start(app)
        if (port != null && blocksToOpen(port)) {
            thread(name = "connect") { startSession(port, cfg) }
        } else {
            startSession(port, cfg)
        }
    }

    /** Opening the bridge or a Bluetooth socket blocks: not on the main thread. */
    private fun blocksToOpen(port: RadioPort) = port.bridge != null || port.bt != null

    private fun startSession(port: RadioPort?, cfg: LinkConfig) {
        if (port == null) {
            appendLog("No radio selected — linking without a radio.")
        } else {
            val err = openRadio(port)
            if (err != null) {
                appendLog("Radio open error: $err")
                main.post {
                    _active.value = false
                    sessionPort = null
                    LinkService.stop(app)
                }
                return
            }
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
        pendingUsb = null
        main.removeCallbacks(reopenRunnable)
        sessionPort = null
        engine.disconnect()
        closeRadio()
        _active.value = false
        LinkService.stop(app)
    }

    /** Opens [port] and hands it to the engine; returns the error, if any. */
    private fun openRadio(port: RadioPort): String? {
        val s = try {
            when {
                port.bt != null -> BluetoothSession.open(port.bt, engine)
                port.bridge != null -> BridgeSession.open(port.bridge, engine)
                else -> UsbSession.open(app, port, engine)
            }
        } catch (e: Exception) {
            return e.message ?: e.toString()
        }
        radioName = port.radioName // before the engine can report it answering
        try {
            if (port.mmdvm) engine.openMMDVMRadio(s, port.label) else engine.openRadio(s, port.label)
        } catch (e: Exception) {
            s.close()
            return e.message ?: e.toString()
        }
        s.start() // feed the engine only once it has the radio
        session = s
        return null
    }

    /**
     * The session's radio link was lost (unplugged, out of Bluetooth range,
     * powered off, or stopped answering): try to reopen it every few seconds
     * until it's back or the session ends. A USB radio is also reopened as
     * soon as it's plugged back in ([radioAttached]).
     */
    private fun scheduleReopen() {
        if (!_active.value || sessionPort == null) return
        main.removeCallbacks(reopenRunnable)
        main.postDelayed(reopenRunnable, REOPEN_DELAY_MS)
    }

    private fun tryReopen() {
        if (!_active.value || session != null || opening) return
        refreshPorts()
        val want = sessionPort
        val usb = app.getSystemService(UsbManager::class.java)
        val port = _ports.value.firstOrNull { p ->
            (if (want != null) p.sameRadio(want) else p.isRadio && p.device != null) &&
                p.device?.let { usb.hasPermission(it) } != false
        }
        if (port == null) {
            scheduleReopen() // not plugged in / not paired: look again later
            return
        }
        reopenAttempts++
        if (reopenAttempts == 1 || reopenAttempts % 10 == 0) {
            appendLog("Reopening ${port.label}…" + if (reopenAttempts > 1) " (attempt $reopenAttempts)" else "")
        }
        opening = true
        val done = { err: String? ->
            opening = false
            if (err == null) {
                reopenAttempts = 0
            } else {
                if (reopenAttempts == 1) appendLog("Radio open error: $err — retrying.")
                scheduleReopen()
            }
        }
        if (blocksToOpen(port)) {
            thread(name = "reopen") {
                val err = openRadio(port)
                main.post {
                    if (!_active.value && err == null) closeRadio() // Disconnect while connecting
                    done(err)
                }
            }
        } else {
            done(openRadio(port))
        }
    }

    /**
     * Radio Check, as on the desktop: opens the radio on [port] (no link),
     * and the radio's next transmission is recorded and played back to it,
     * so the user hears how they sound. The radio closes again when the
     * check ends. Only while no link session is running.
     */
    fun startRadioCheck(port: RadioPort?) {
        if (_active.value || _check.value != CheckState.Idle || opening) return
        if (port == null) {
            appendLog("Radio Check: no radio selected.")
            return
        }
        val usb = app.getSystemService(UsbManager::class.java)
        val dev = port.device
        if (dev != null && !usb.hasPermission(dev)) {
            pendingUsb = { startRadioCheck(port) }
            val intent = Intent(ACTION_USB_PERMISSION).setPackage(app.packageName)
            val flags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
            usb.requestPermission(dev, PendingIntent.getBroadcast(app, 0, intent, flags))
            appendLog("Asking for permission to use ${port.label}…")
            return
        }
        silent = false
        sessionPort = port // for the radio's setup hint if it doesn't answer
        checkSession = true
        _check.value = CheckState.Opening
        val open = {
            val err = openRadio(port)
            main.post { radioCheckOpened(err) }
        }
        if (blocksToOpen(port)) thread(name = "radio-check") { open() } else open()
    }

    private fun radioCheckOpened(err: String?) {
        if (!checkSession) { // cancelled while opening
            if (err == null) closeRadio()
            return
        }
        if (err != null) {
            appendLog("Radio Check: can't open the radio: $err")
            endRadioCheck()
            return
        }
        try {
            engine.armRadioCheck() // reports Armed
        } catch (e: Exception) {
            endRadioCheck("Radio Check: ${e.message}")
        }
    }

    /** Cancels the Radio Check in progress and closes its radio. */
    fun cancelRadioCheck() {
        if (checkSession) endRadioCheck("Radio Check cancelled.")
    }

    /** Ends a Radio Check session, closing its radio; logs [msg] if set. Main thread. */
    private fun endRadioCheck(msg: String? = null) {
        if (!checkSession) return
        checkSession = false
        pendingUsb = null
        sessionPort = null
        engine.cancelRadioCheck()
        closeRadio()
        _check.value = CheckState.Idle
        msg?.let { appendLog(it) }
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
                    val next = pendingUsb
                    pendingUsb = null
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
     * A USB device was plugged in. During a session that lost its radio (or
     * started without one), reopen it if we may use it (accepting the "Open
     * RefConnect?" prompt grants that).
     */
    fun radioAttached() {
        refreshPorts()
        if (!_active.value || session != null) return
        main.removeCallbacks(reopenRunnable)
        tryReopen()
    }

    private fun usbDevice(intent: Intent): UsbDevice? =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            intent.getParcelableExtra(UsbManager.EXTRA_DEVICE, UsbDevice::class.java)
        } else {
            @Suppress("DEPRECATION")
            intent.getParcelableExtra(UsbManager.EXTRA_DEVICE)
        }

    /** Adds [line] to the activity log; [ownLine] = from Kotlin, so not yet in Go's log file. */
    private fun appendLog(line: String, ownLine: Boolean = true) {
        if (ownLine) Mobile.appLog(line) else Log.i(TAG, line)
        val stamped = "${synchronized(timeFmt) { timeFmt.format(Date()) }}  $line"
        _log.update { (listOf(stamped) + it).take(LOG_MAX) }
    }

    // --- mobile.Listener: called on Go goroutines, must not block. ---

    override fun onLog(line: String) = appendLog(line, ownLine = false) // Go logged it already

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
        when (state) {
            Mobile.RadioSilent -> silent = true
            Mobile.RadioAnswering -> silent = false
        }
        val name = radioName
        val shown = when {
            state == Mobile.RadioAnswering && name != null -> name
            state == Mobile.RadioLost && _active.value -> "$text — reconnecting…"
            else -> text
        }
        val hint = if (silent && (state == Mobile.RadioSilent || state == Mobile.RadioLost)) hintFor(sessionPort) else null
        _radio.value = RadioUi(state, shown, hint)
        if (state == Mobile.RadioLost) {
            session = null // the engine has closed it
            main.post {
                if (checkSession) endRadioCheck("Radio Check ended: the radio connection was lost.")
                else scheduleReopen()
            }
        }
    }

    /** How to put [port]'s radio into gateway mode (settings from the wiki). */
    private fun hintFor(port: RadioPort?): String = when {
        port?.mmdvm == true ->
            "TH-D75: set Menu 985 (DV Gateway interface) to ${if (port.bt != null) "Bluetooth" else "USB"}, " +
                "then Menu 650 (DV Gateway Mode) to Reflector TERM Mode."
        else -> "IC-705: MENU > 2 > DV GW > Gateway Select = External Gateway (USB (B)), " +
            "then MENU > 2 > DV GW > <<Terminal Mode>>."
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

    override fun onLinkStats(statsJSON: String) {
        val o = JSONObject(statsJSON)
        val hist = o.optJSONArray("history") ?: JSONArray()
        _linkStats.value = LinkStatsUi(
            quality = o.optInt("quality"),
            label = o.optString("label"),
            summary = o.optString("summary"),
            history = List(hist.length()) { i ->
                val b = hist.getJSONObject(i)
                LossBin(b.optInt("expected"), b.optInt("lost"), b.optInt("quality"), b.optBoolean("sparse"))
            },
        )
    }

    override fun onRadioCheck(state: Int) {
        when (state) {
            Mobile.CheckArmed -> _check.value = CheckState.Armed
            Mobile.CheckRecording -> _check.value = CheckState.Recording
            Mobile.CheckPlaying -> _check.value = CheckState.Playing
            // Finished (or failed): close the radio the check opened.
            else -> main.post { if (checkSession && _check.value != CheckState.Opening) endRadioCheck() }
        }
    }
}
