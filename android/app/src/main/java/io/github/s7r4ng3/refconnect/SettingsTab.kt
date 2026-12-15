package io.github.s7r4ng3.refconnect

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.automirrored.filled.List
import androidx.compose.material.icons.filled.Info
import androidx.compose.material3.Card
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.s7r4ng3.refconnect.mobile.Mobile

/** A page opened from the Settings list. */
private enum class SettingsPage { Log, About }

/** The Settings tab: app preferences, with the activity log and About as sub-pages. */
@Composable
fun SettingsTab(settings: Settings, theme: ThemeMode, onTheme: (ThemeMode) -> Unit) {
    var page by rememberSaveable { mutableStateOf<SettingsPage?>(null) }
    BackHandler(enabled = page != null) { page = null }
    when (page) {
        SettingsPage.Log -> { LogScreen(onBack = { page = null }); return }
        SettingsPage.About -> { AboutScreen(onBack = { page = null }); return }
        null -> {}
    }
    LazyColumn(
        contentPadding = PaddingValues(12.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
        modifier = Modifier.fillMaxSize(),
    ) {
        item { AppearanceCard(theme, onTheme) }
        item { DebugLogCard(settings) }
        item {
            NavRow(Icons.AutoMirrored.Filled.List, "Activity log", "Link, radio and reflector events") {
                page = SettingsPage.Log
            }
        }
        item {
            NavRow(Icons.Default.Info, "About RefConnect", "Version ${BuildConfig.VERSION_NAME}, source code, licences") {
                page = SettingsPage.About
            }
        }
    }
}

/** The activity log, opened from Settings; [onBack] returns there. */
@Composable
private fun LogScreen(onBack: () -> Unit) {
    val lines by Core.log.collectAsStateWithLifecycle()
    Column(Modifier.fillMaxSize()) {
        SubPageHeader("Activity log", onBack)
        LazyColumn(
            contentPadding = PaddingValues(start = 12.dp, end = 12.dp, bottom = 12.dp),
            modifier = Modifier.fillMaxSize(),
        ) {
            items(lines) {
                Text(it, fontFamily = FontFamily.Monospace, style = MaterialTheme.typography.bodySmall)
            }
        }
    }
}

/** A Settings sub-page's title row, with a back arrow. */
@Composable
fun SubPageHeader(title: String, onBack: () -> Unit) {
    Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(4.dp)) {
        IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "Back") }
        Spacer(Modifier.width(4.dp))
        Text(title, style = MaterialTheme.typography.titleLarge)
    }
}

/** Light, dark, or follow the phone. */
@Composable
private fun AppearanceCard(theme: ThemeMode, onTheme: (ThemeMode) -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Appearance", style = MaterialTheme.typography.titleMedium)
            SingleChoiceSegmentedButtonRow(Modifier.fillMaxWidth()) {
                ThemeMode.entries.forEachIndexed { i, m ->
                    SegmentedButton(
                        selected = theme == m,
                        onClick = { onTheme(m) },
                        shape = SegmentedButtonDefaults.itemShape(i, ThemeMode.entries.size),
                    ) { Text(m.name) }
                }
            }
        }
    }
}

/** Verbose protocol logging, for capturing detail for a bug report. */
@Composable
private fun DebugLogCard(settings: Settings) {
    var on by rememberSaveable { mutableStateOf(settings.loadDebugLog()) }
    val set: (Boolean) -> Unit = {
        on = it
        settings.saveDebugLog(it)
        Mobile.setDebugLog(it)
    }
    Card(Modifier.fillMaxWidth()) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.fillMaxWidth().toggleable(value = on, role = Role.Switch, onValueChange = set)
                .padding(16.dp),
        ) {
            Column(Modifier.weight(1f)) {
                Text("Debug logging", style = MaterialTheme.typography.bodyLarge)
                Text(
                    "Detailed protocol logs to logcat (adb logcat GoLog:I *:S), not the activity log",
                    style = MaterialTheme.typography.bodySmall,
                )
            }
            Spacer(Modifier.width(16.dp))
            Switch(checked = on, onCheckedChange = null)
        }
    }
}

/** A Settings row that opens a sub-page. */
@Composable
private fun NavRow(icon: ImageVector, title: String, subtitle: String, onClick: () -> Unit) {
    Card(Modifier.fillMaxWidth()) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.fillMaxWidth().clickable(onClick = onClick).padding(16.dp),
        ) {
            Icon(icon, contentDescription = null)
            Spacer(Modifier.width(16.dp))
            Column(Modifier.weight(1f)) {
                Text(title, style = MaterialTheme.typography.bodyLarge)
                Text(subtitle, style = MaterialTheme.typography.bodySmall)
            }
            Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null)
        }
    }
}
