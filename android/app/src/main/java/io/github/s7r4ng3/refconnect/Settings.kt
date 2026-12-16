package io.github.s7r4ng3.refconnect

import android.content.Context
import io.github.s7r4ng3.refconnect.mobile.LinkConfig
import io.github.s7r4ng3.refconnect.mobile.Mobile

/** What the Link screen's fields hold; saved between runs. */
data class Form(
    val callsign: String = "",
    val suffix: String = "D",
    val repeater: Boolean = false,
    // Reflector mode
    val family: String = "REF",
    val number: String = "001",
    val module: String = "C",
    val host: String = "ref001.dstargateway.org",
    // Repeater mode
    val repCall: String = "",
    val repModule: String = "B",
    val repHost: String = "",
    val repProtocol: String = "DPlus",
) {
    /** The engine's LinkConfig for this form. */
    fun linkConfig(): LinkConfig = Mobile.newLinkConfig().also { c ->
        c.callsign = callsign.trim()
        c.suffix = suffix.trim()
        if (repeater) {
            c.repeater = true
            c.targetCall = repCall.trim().uppercase()
            c.module = repModule
            c.name = "${c.targetCall} $repModule"
            c.protocol = repProtocol
            c.host = repHost.trim()
            c.port = Reflectors.repeaterPort(repProtocol)
        } else {
            val fam = Reflectors.family(family)
            c.targetCall = (fam.prefix + number.trim()).uppercase()
            c.module = module
            c.name = "${c.targetCall} $module"
            c.protocol = fam.protocol
            c.host = host.trim()
            c.port = fam.port
        }
    }
}

/** The app's colour theme; System follows the phone's dark-mode setting. */
enum class ThemeMode { System, Light, Dark }

class Settings(context: Context) {
    private val prefs = context.getSharedPreferences("refconnect", Context.MODE_PRIVATE)

    fun load(): Form {
        val d = Form()
        return Form(
            callsign = prefs.getString("callsign", d.callsign)!!,
            suffix = prefs.getString("suffix", d.suffix)!!,
            repeater = prefs.getBoolean("repeater", d.repeater),
            family = prefs.getString("family", d.family)!!,
            number = prefs.getString("number", d.number)!!,
            module = prefs.getString("module", d.module)!!,
            host = prefs.getString("host", d.host)!!,
            repCall = prefs.getString("rep_call", d.repCall)!!,
            repModule = prefs.getString("rep_module", d.repModule)!!,
            repHost = prefs.getString("rep_host", d.repHost)!!,
            repProtocol = prefs.getString("rep_protocol", d.repProtocol)!!,
        )
    }

    fun loadTheme(): ThemeMode =
        ThemeMode.entries.firstOrNull { it.name == prefs.getString("theme", null) } ?: ThemeMode.System

    fun saveTheme(m: ThemeMode) {
        prefs.edit().putString("theme", m.name).apply()
    }

    /** Verbose protocol logging to logcat (Go's debuglog); off by default. */
    fun loadDebugLog(): Boolean = prefs.getBoolean("debug_log", false)

    fun saveDebugLog(on: Boolean) {
        prefs.edit().putBoolean("debug_log", on).apply()
    }

    fun save(f: Form) {
        prefs.edit()
            .putString("callsign", f.callsign)
            .putString("suffix", f.suffix)
            .putBoolean("repeater", f.repeater)
            .putString("family", f.family)
            .putString("number", f.number)
            .putString("module", f.module)
            .putString("host", f.host)
            .remove("port") // no longer user-set; the family picks it
            .putString("rep_call", f.repCall)
            .putString("rep_module", f.repModule)
            .putString("rep_host", f.repHost)
            .putString("rep_protocol", f.repProtocol)
            .apply()
    }
}
