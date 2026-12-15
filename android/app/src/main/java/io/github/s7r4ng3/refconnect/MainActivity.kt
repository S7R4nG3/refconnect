package io.github.s7r4ng3.refconnect

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.graphics.Color as AndroidColor
import android.hardware.usb.UsbManager
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.SystemBarStyle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Home
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ExposedDropdownMenuBox
import androidx.compose.material3.ExposedDropdownMenuDefaults
import androidx.compose.material3.FilledTonalButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.MenuAnchorType
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.dynamicDarkColorScheme
import androidx.compose.material3.dynamicLightColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.s7r4ng3.refconnect.mobile.Mobile

// enableEdgeToEdge's default navigation-bar scrims (for 3-button nav before API 29).
private val LightScrim = AndroidColor.argb(0xe6, 0xFF, 0xFF, 0xFF)
private val DarkScrim = AndroidColor.argb(0x80, 0x1b, 0x1b, 0x1b)

/** Colours of a transmitting station: blue from the network, red for our TX (as on the desktop). */
private val ColorRX = Color(0xFF2196F3)
private val ColorTX = Color(0xFFE53935)

class MainActivity : ComponentActivity() {
    private val notifPermission = registerForActivityResult(ActivityResultContracts.RequestPermission()) {}

    override fun onCreate(savedInstanceState: Bundle?) {
        enableEdgeToEdge() // forced from targetSdk 35; this also picks readable status bar icons
        super.onCreate(savedInstanceState)
        val settings = Settings(this)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            notifPermission.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
        handleIntent(intent)
        setContent {
            var theme by remember { mutableStateOf(settings.loadTheme()) }
            val dark = when (theme) {
                ThemeMode.System -> isSystemInDarkTheme()
                ThemeMode.Light -> false
                ThemeMode.Dark -> true
            }
            // Status/navigation bar icons follow the app's theme, not the phone's.
            LaunchedEffect(dark) {
                enableEdgeToEdge(
                    statusBarStyle = SystemBarStyle.auto(AndroidColor.TRANSPARENT, AndroidColor.TRANSPARENT) { dark },
                    navigationBarStyle = SystemBarStyle.auto(LightScrim, DarkScrim) { dark },
                )
            }
            RefConnectTheme(dark) {
                RefConnectScreen(settings, theme) { theme = it; settings.saveTheme(it) }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleIntent(intent)
    }

    override fun onResume() {
        super.onResume()
        Core.refreshPorts()
    }

    /** Launched by plugging in a radio: the system granted USB permission. */
    private fun handleIntent(intent: Intent?) {
        if (intent?.action == UsbManager.ACTION_USB_DEVICE_ATTACHED) Core.radioAttached()
    }
}

@Composable
private fun RefConnectTheme(dark: Boolean, content: @Composable () -> Unit) {
    val ctx = LocalContext.current
    val scheme = when {
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.S -> if (dark) dynamicDarkColorScheme(ctx) else dynamicLightColorScheme(ctx)
        dark -> darkColorScheme()
        else -> lightColorScheme()
    }
    MaterialTheme(colorScheme = scheme, content = content)
}

@Composable
private fun RefConnectScreen(settings: Settings, theme: ThemeMode, onTheme: (ThemeMode) -> Unit) {
    var tab by rememberSaveable { mutableIntStateOf(0) }
    Scaffold(
        bottomBar = {
            NavigationBar {
                NavigationBarItem(
                    selected = tab == 0, onClick = { tab = 0 },
                    icon = { Icon(Icons.Default.Home, null) }, label = { Text("Link") },
                )
                NavigationBarItem(
                    selected = tab == 1, onClick = { tab = 1 },
                    icon = { Icon(Icons.AutoMirrored.Filled.List, null) }, label = { Text("Log") },
                )
                NavigationBarItem(
                    selected = tab == 2, onClick = { tab = 2 },
                    icon = { Icon(Icons.Default.Settings, null) }, label = { Text("Settings") },
                )
            }
        },
    ) { padding ->
        Box(Modifier.padding(padding)) {
            when (tab) {
                0 -> LinkTab(settings)
                1 -> LogTab()
                else -> SettingsTab(theme, onTheme)
            }
        }
    }
}

@Composable
private fun LinkTab(settings: Settings) {
    var form by remember { mutableStateOf(settings.load()) }
    val update: (Form) -> Unit = { form = it; settings.save(it) }
    val active by Core.active.collectAsStateWithLifecycle()
    val heard by Core.heard.collectAsStateWithLifecycle()
    val ports by Core.ports.collectAsStateWithLifecycle()
    val check by Core.check.collectAsStateWithLifecycle()
    val checking = check != CheckState.Idle
    var portKey by rememberSaveable { mutableStateOf<String?>(null) }
    // The chosen port, else the best one; null = no radio.
    val port = ports.firstOrNull { it.key == portKey } ?: ports.firstOrNull()

    LazyColumn(
        contentPadding = PaddingValues(12.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
        modifier = Modifier.fillMaxSize(),
    ) {
        item(key = "status") { StatusCard() }
        // The form is fixed for the life of a link (the status card names the
        // target), so hide it while one is up.
        if (!active) {
            item(key = "target") { Box(Modifier.animateItem()) { TargetCard(form, enabled = true, update) } }
            item(key = "station") { Box(Modifier.animateItem()) { StationCard(form, enabled = true, update) } }
            item(key = "radio") {
                Box(Modifier.animateItem()) { RadioCard(ports, port, check) { portKey = it.key } }
            }
        }
        item(key = "button") {
            if (active) {
                Button(
                    onClick = { Core.disconnect() },
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error),
                    modifier = Modifier.fillMaxWidth(),
                ) { Text("Disconnect") }
            } else {
                Button(
                    onClick = { Core.connect(port, form.linkConfig()) },
                    enabled = !checking, // a Radio Check has the radio
                    modifier = Modifier.fillMaxWidth(),
                ) {
                    Text("Connect")
                }
            }
        }
        item(key = "heard-title") { Text("Last Heard", style = MaterialTheme.typography.titleMedium) }
        if (heard.isEmpty()) {
            item(key = "heard-empty") { Text("Nobody heard yet.", style = MaterialTheme.typography.bodyMedium) }
        }
        items(heard, key = { it.call }) { HeardItem(it) }
    }
}

@Composable
private fun StatusCard() {
    val link by Core.link.collectAsStateWithLifecycle()
    val radio by Core.radio.collectAsStateWithLifecycle()
    val act by Core.activity.collectAsStateWithLifecycle()
    val linkColor = when (link.state) {
        Mobile.LinkConnected -> MaterialTheme.colorScheme.primary
        Mobile.LinkError -> MaterialTheme.colorScheme.error
        else -> MaterialTheme.colorScheme.onSurface
    }
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    link.text, color = linkColor, style = MaterialTheme.typography.titleMedium,
                    modifier = Modifier.weight(1f),
                )
                Light("RX", act.rx, ColorRX)
                Spacer(Modifier.width(12.dp))
                Light("TX", act.tx, ColorTX)
            }
            LinkHealth()
            val radioColor = if (radio.state == Mobile.RadioSilent || radio.state == Mobile.RadioLost) {
                MaterialTheme.colorScheme.error
            } else {
                MaterialTheme.colorScheme.onSurfaceVariant
            }
            Text(radio.text, color = radioColor, style = MaterialTheme.typography.bodyMedium)
            radio.hint?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
        }
    }
}

@Composable
private fun Light(label: String, on: Boolean, color: Color) {
    Row(verticalAlignment = Alignment.CenterVertically) {
        Box(
            Modifier
                .size(14.dp)
                .background(if (on) color else MaterialTheme.colorScheme.outlineVariant, CircleShape),
        )
        Spacer(Modifier.width(4.dp))
        Text(label, style = MaterialTheme.typography.labelMedium)
    }
}

@Composable
private fun StationCard(form: Form, enabled: Boolean, update: (Form) -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Row(Modifier.padding(16.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedTextField(
                value = form.callsign,
                onValueChange = { update(form.copy(callsign = it.uppercase().filter { c -> !c.isWhitespace() }.take(7))) },
                label = { Text("Callsign") },
                singleLine = true,
                enabled = enabled,
                keyboardOptions = callsignKeyboard,
                modifier = Modifier.weight(2f),
            )
            Dropdown(
                "Suffix", listOf(" ") + Reflectors.modules, form.suffix, { if (it == " ") "none" else it },
                enabled, Modifier.weight(1f),
            ) { update(form.copy(suffix = it)) }
        }
    }
}

private val callsignKeyboard = KeyboardOptions(
    capitalization = KeyboardCapitalization.Characters,
    keyboardType = KeyboardType.Ascii,
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun TargetCard(form: Form, enabled: Boolean, update: (Form) -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            SingleChoiceSegmentedButtonRow(Modifier.fillMaxWidth()) {
                listOf("Reflector", "Repeater").forEachIndexed { i, label ->
                    SegmentedButton(
                        selected = form.repeater == (i == 1),
                        onClick = { update(form.copy(repeater = i == 1)) },
                        enabled = enabled,
                        shape = SegmentedButtonDefaults.itemShape(i, 2),
                    ) { Text(label) }
                }
            }
            if (form.repeater) RepeaterFields(form, enabled, update) else ReflectorFields(form, enabled, update)
        }
    }
}

@Composable
private fun ReflectorFields(form: Form, enabled: Boolean, update: (Form) -> Unit) {
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Dropdown("Type", Reflectors.families.map { it.prefix }, form.family, { it }, enabled, Modifier.weight(1f)) {
            val fam = Reflectors.family(it)
            update(form.copy(family = it, host = fam.defaultHost(form.number)))
        }
        OutlinedTextField(
            value = form.number,
            onValueChange = {
                val n = it.uppercase().filter { c -> c.isLetterOrDigit() }.take(3)
                update(form.copy(number = n, host = Reflectors.family(form.family).defaultHost(n)))
            },
            label = { Text("Number") },
            singleLine = true,
            enabled = enabled,
            keyboardOptions = callsignKeyboard,
            modifier = Modifier.weight(1f),
        )
        Dropdown("Module", Reflectors.modules, form.module, { it }, enabled, Modifier.weight(1f)) {
            update(form.copy(module = it))
        }
    }
    OutlinedTextField(
        value = form.host,
        onValueChange = { update(form.copy(host = it.trim())) },
        label = { Text("Host") },
        singleLine = true,
        enabled = enabled,
        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
        modifier = Modifier.fillMaxWidth(),
    )
}

@Composable
private fun RepeaterFields(form: Form, enabled: Boolean, update: (Form) -> Unit) {
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        OutlinedTextField(
            value = form.repCall,
            onValueChange = { update(form.copy(repCall = it.uppercase().filter { c -> !c.isWhitespace() }.take(7))) },
            label = { Text("Repeater") },
            singleLine = true,
            enabled = enabled,
            keyboardOptions = callsignKeyboard,
            modifier = Modifier.weight(2f),
        )
        Dropdown("Module", Reflectors.modules, form.repModule, { it }, enabled, Modifier.weight(1f)) {
            update(form.copy(repModule = it))
        }
    }
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        OutlinedTextField(
            value = form.repHost,
            onValueChange = { update(form.copy(repHost = it.trim())) },
            label = { Text("Gateway host") },
            singleLine = true,
            enabled = enabled,
            keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri),
            modifier = Modifier.weight(2f),
        )
        Dropdown(
            "Protocol", Reflectors.repeaterProtocols.map { it.first }, form.repProtocol, { it },
            enabled, Modifier.weight(1.3f),
        ) { update(form.copy(repProtocol = it)) }
    }
}

@Composable
private fun RadioCard(ports: List<RadioPort>, port: RadioPort?, check: CheckState, onSelect: (RadioPort) -> Unit) {
    val enabled = check == CheckState.Idle // the radio is fixed while a Radio Check runs
    val btAllowed by Core.btAllowed.collectAsStateWithLifecycle()
    val btPermission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) {
        Core.refreshPorts()
    }
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (ports.isEmpty()) {
                    Text(
                        "No radio found. Connect an IC-705 or TH-D75 by USB with an OTG cable, " +
                            "or pair a TH-D75 in Android's Bluetooth settings.",
                        style = MaterialTheme.typography.bodyMedium,
                        modifier = Modifier.weight(1f),
                    )
                } else {
                    Dropdown("Radio port", ports, port ?: ports[0], { it.label }, enabled, Modifier.weight(1f), onSelect)
                }
                IconButton(onClick = { Core.refreshPorts() }, enabled = enabled) {
                    Icon(Icons.Default.Refresh, contentDescription = "Rescan radios")
                }
            }
            if (ports.isNotEmpty()) RadioCheckRow(port ?: ports[0], check)
            // Android 12+ asks before an app may see paired Bluetooth devices.
            if (!btAllowed && Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                TextButton(onClick = { btPermission.launch(Manifest.permission.BLUETOOTH_CONNECT) }, enabled = enabled) {
                    Text("Use a TH-D75 over Bluetooth")
                }
            }
        }
    }
}

/**
 * Radio Check, as on the desktop: one button that starts a check, then shows
 * its progress with a cancel icon (tapping it cancels), and a line saying
 * what to do next.
 */
@Composable
private fun RadioCheckRow(port: RadioPort, check: CheckState) {
    val hint = when (check) {
        CheckState.Idle -> "Hear how you sound: your next transmission plays back on your radio."
        CheckState.Opening -> "Opening the radio…"
        CheckState.Armed -> "Talk, then unkey. It plays back on your radio."
        CheckState.Recording -> "Unkey when you're done."
        CheckState.Playing -> "Listen on your radio. Keying up stops it."
    }
    Row(
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        modifier = Modifier.fillMaxWidth().padding(top = 8.dp),
    ) {
        val content: @Composable () -> Unit = {
            val idle = check == CheckState.Idle || check == CheckState.Opening
            Icon(if (idle) Icons.Default.PlayArrow else Icons.Default.Close, null, Modifier.size(18.dp))
            Spacer(Modifier.width(8.dp))
            Text(
                when (check) {
                    CheckState.Idle -> "Radio Check"
                    CheckState.Opening -> "Opening…"
                    CheckState.Armed -> "Key up now"
                    CheckState.Recording -> "Recording…"
                    CheckState.Playing -> "Playing back…"
                },
            )
        }
        val cancel = Modifier.semantics { contentDescription = "Cancel Radio Check" }
        when (check) {
            CheckState.Idle -> OutlinedButton(onClick = { Core.startRadioCheck(port) }) { content() }
            CheckState.Opening -> OutlinedButton(onClick = {}, enabled = false) { content() }
            // Armed stands out: the user has to act.
            CheckState.Armed -> Button(onClick = { Core.cancelRadioCheck() }, modifier = cancel) { content() }
            else -> FilledTonalButton(onClick = { Core.cancelRadioCheck() }, modifier = cancel) { content() }
        }
        Text(
            hint, style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant,
            modifier = Modifier.weight(1f),
        )
    }
}

@Composable
private fun HeardItem(row: HeardRow) {
    val color = when {
        !row.active -> MaterialTheme.colorScheme.onSurface
        row.net -> ColorRX
        else -> ColorTX
    }
    Column(Modifier.fillMaxWidth()) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text(row.time, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
            Spacer(Modifier.width(12.dp))
            Text(
                row.call, color = color,
                fontWeight = if (row.active) FontWeight.Bold else FontWeight.Normal,
                fontFamily = FontFamily.Monospace,
                modifier = Modifier.weight(1f),
            )
            Text(row.target, style = MaterialTheme.typography.bodySmall)
        }
        if (row.message.isNotBlank()) {
            Text(
                row.message, style = MaterialTheme.typography.bodySmall,
                maxLines = 1, overflow = TextOverflow.Ellipsis,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
        }
        HorizontalDivider(Modifier.padding(top = 6.dp))
    }
}

@Composable
private fun LogTab() {
    val lines by Core.log.collectAsStateWithLifecycle()
    LazyColumn(contentPadding = PaddingValues(12.dp), modifier = Modifier.fillMaxSize()) {
        items(lines) {
            Text(it, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun <T> Dropdown(
    label: String,
    options: List<T>,
    selected: T,
    text: (T) -> String,
    enabled: Boolean,
    modifier: Modifier = Modifier,
    onSelect: (T) -> Unit,
) {
    var expanded by remember { mutableStateOf(false) }
    ExposedDropdownMenuBox(
        expanded = expanded && enabled,
        onExpandedChange = { if (enabled) expanded = it },
        modifier = modifier,
    ) {
        OutlinedTextField(
            value = text(selected),
            onValueChange = {},
            readOnly = true,
            enabled = enabled,
            singleLine = true,
            label = { Text(label) },
            trailingIcon = { ExposedDropdownMenuDefaults.TrailingIcon(expanded) },
            modifier = Modifier
                .menuAnchor(MenuAnchorType.PrimaryNotEditable, enabled)
                .fillMaxWidth(),
        )
        ExposedDropdownMenu(expanded = expanded && enabled, onDismissRequest = { expanded = false }) {
            options.forEach { o ->
                DropdownMenuItem(text = { Text(text(o)) }, onClick = { onSelect(o); expanded = false })
            }
        }
    }
}
