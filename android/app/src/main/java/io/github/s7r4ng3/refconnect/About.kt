package io.github.s7r4ng3.refconnect

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.KeyboardArrowDown
import androidx.compose.material.icons.filled.KeyboardArrowUp
import androidx.compose.material3.Card
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

private const val SOURCE_URL = "https://github.com/S7R4nG3/refconnect"

/** A bundled component and its licence text (assets/licenses/…). */
private data class Notice(val name: String, val license: String, val asset: String, val note: String? = null)

// Everything compiled into the app. Keep in step with go.mod (`go list -deps ./mobile`)
// and app/build.gradle.kts; the texts in assets/licenses come from each project.
private val notices = listOf(
    Notice("Go standard library, golang.org/x/sys, golang.org/x/mobile", "BSD 3-Clause", "go.txt"),
    Notice("go.bug.st/serial", "BSD 3-Clause", "go-serial.txt"),
    Notice("gopkg.in/yaml.v3", "MIT and Apache 2.0", "yaml.txt"),
    Notice("usb-serial-for-android", "MIT", "usb-serial-for-android.txt"),
    Notice(
        "AndroidX: Core, Activity, Lifecycle, Compose, Material 3", "Apache 2.0", "apache-2.0.txt",
        "Copyright The Android Open Source Project",
    ),
    Notice(
        "Kotlin standard library, kotlinx.coroutines", "Apache 2.0", "apache-2.0.txt",
        "Copyright JetBrains s.r.o. and Kotlin Programming Language contributors",
    ),
)

/** The About page, opened from Settings; [onBack] returns there. */
@Composable
fun AboutScreen(onBack: () -> Unit) {
    val uri = LocalUriHandler.current
    Column(Modifier.fillMaxSize()) {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(4.dp)) {
            IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "Back") }
            Spacer(Modifier.width(4.dp))
            Text("About", style = MaterialTheme.typography.titleLarge)
        }
        LazyColumn(
            contentPadding = PaddingValues(start = 12.dp, end = 12.dp, bottom = 12.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
            modifier = Modifier.fillMaxSize(),
        ) {
            item {
                Card(Modifier.fillMaxWidth()) {
                    Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        Text("RefConnect", style = MaterialTheme.typography.titleLarge)
                        Text(
                            "Version ${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE})",
                            style = MaterialTheme.typography.bodyMedium,
                        )
                        Text(
                            "A D-STAR reflector client: it links your radio to D-STAR reflectors and " +
                                "repeater gateways over the internet. Transmitting needs an amateur radio licence.",
                            style = MaterialTheme.typography.bodyMedium,
                        )
                        Text(
                            "RefConnect is free software under the GNU General Public License v3.",
                            style = MaterialTheme.typography.bodyMedium,
                        )
                        TextButton(onClick = { uri.openUri(SOURCE_URL) }) { Text("Source code on GitHub") }
                    }
                }
            }
            item { LicenseCard(Notice("RefConnect", "GNU GPL v3", "gpl-3.0.txt")) }
            item { Text("Open-source components", style = MaterialTheme.typography.titleMedium) }
            items(notices) { LicenseCard(it) }
        }
    }
}

/** A component's name and licence; tap to show the licence text. */
@Composable
private fun LicenseCard(n: Notice) {
    var open by rememberSaveable(n.name) { mutableStateOf(false) }
    Card(Modifier.fillMaxWidth()) {
        Column {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.fillMaxWidth().clickable { open = !open }.padding(16.dp),
            ) {
                Column(Modifier.weight(1f)) {
                    Text(n.name, style = MaterialTheme.typography.bodyLarge)
                    Text(n.license, style = MaterialTheme.typography.bodySmall)
                }
                Icon(
                    if (open) Icons.Default.KeyboardArrowUp else Icons.Default.KeyboardArrowDown,
                    contentDescription = if (open) "Hide licence" else "Show licence",
                )
            }
            if (open) {
                HorizontalDivider()
                val ctx = LocalContext.current
                val text = remember(n.asset) {
                    ctx.assets.open("licenses/${n.asset}").bufferedReader().use { it.readText() }
                }
                Column(Modifier.padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    n.note?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
                    Text(text, fontFamily = FontFamily.Monospace, fontSize = 11.sp, lineHeight = 14.sp)
                }
            }
        }
    }
}
