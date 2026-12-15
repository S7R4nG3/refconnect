package io.github.s7r4ng3.refconnect

import android.os.Build
import android.widget.Toast
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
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
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.vectorResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.s7r4ng3.refconnect.mobile.Mobile
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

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
        item { DownloadLogsRow() }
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
                    "Detailed protocol logs, for reporting a problem; included in Download logs",
                    style = MaterialTheme.typography.bodySmall,
                )
            }
            Spacer(Modifier.width(16.dp))
            Switch(checked = on, onCheckedChange = null)
        }
    }
}

/**
 * Saves the last 10 days of logs as one text file in Downloads. Android 8–9
 * can't write there without a storage permission, so it asks where to save.
 */
@Composable
private fun DownloadLogsRow() {
    val ctx = LocalContext.current
    val scope = rememberCoroutineScope()
    var saving by remember { mutableStateOf(false) }
    fun run(done: String, save: () -> Unit) {
        saving = true
        scope.launch {
            val msg = withContext(Dispatchers.IO) {
                try {
                    save(); done
                } catch (e: Exception) {
                    "Couldn't save the logs: ${e.message}"
                }
            }
            saving = false
            Toast.makeText(ctx, msg, Toast.LENGTH_LONG).show()
        }
    }
    val pick = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("text/plain")) { uri ->
        if (uri != null) run("Logs saved") { LogExport.save(ctx, uri) }
    }
    NavRow(
        ImageVector.vectorResource(R.drawable.ic_download), "Download logs",
        if (saving) "Saving…" else "Save the last 10 days of logs to Downloads, to report a problem",
        chevron = false, enabled = !saving,
    ) {
        val name = LogExport.fileName()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            run("Logs saved to Downloads") { LogExport.saveToDownloads(ctx, name) }
        } else {
            pick.launch(name)
        }
    }
}

/** A Settings row: opens a sub-page (with a chevron), or runs an action. */
@Composable
private fun NavRow(
    icon: ImageVector,
    title: String,
    subtitle: String,
    chevron: Boolean = true,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    Card(Modifier.fillMaxWidth()) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            modifier = Modifier.fillMaxWidth().clickable(enabled = enabled, onClick = onClick).padding(16.dp),
        ) {
            Icon(icon, contentDescription = null)
            Spacer(Modifier.width(16.dp))
            Column(Modifier.weight(1f)) {
                Text(title, style = MaterialTheme.typography.bodyLarge)
                Text(subtitle, style = MaterialTheme.typography.bodySmall)
            }
            if (chevron) Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null)
        }
    }
}
