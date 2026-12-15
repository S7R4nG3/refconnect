package io.github.s7r4ng3.refconnect

import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Build
import android.provider.MediaStore
import androidx.annotation.RequiresApi
import java.io.File
import java.io.IOException
import java.io.OutputStream
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

/**
 * The Go core's log files (one per app start, kept 10 days: Go's
 * internal/logfile) and saving them as one text file for the user.
 */
object LogExport {
    /** Where the Go core writes its log files, in the app's private storage. */
    fun dir(context: Context) = File(context.filesDir, "logs")

    /** A name for a saved copy, e.g. RefConnect-logs-2026-12-15_18-12.txt. */
    fun fileName(): String =
        "RefConnect-logs-" + SimpleDateFormat("yyyy-MM-dd_HH-mm", Locale.US).format(Date()) + ".txt"

    /** Saves the logs as [name] in Downloads, with no permission needed (Android 10+). */
    @RequiresApi(Build.VERSION_CODES.Q)
    fun saveToDownloads(context: Context, name: String) {
        val resolver = context.contentResolver
        val values = ContentValues().apply {
            put(MediaStore.Downloads.DISPLAY_NAME, name)
            put(MediaStore.Downloads.MIME_TYPE, "text/plain")
            put(MediaStore.Downloads.IS_PENDING, 1)
        }
        val uri = resolver.insert(MediaStore.Downloads.EXTERNAL_CONTENT_URI, values)
            ?: throw IOException("couldn't create $name in Downloads")
        try {
            save(context, uri)
            values.clear()
            values.put(MediaStore.Downloads.IS_PENDING, 0)
            resolver.update(uri, values, null, null)
        } catch (e: Exception) {
            resolver.delete(uri, null, null)
            throw e
        }
    }

    /** Saves the logs to [uri]: a Downloads entry, or a file the user picked (Android 8–9). */
    fun save(context: Context, uri: Uri) {
        val out = context.contentResolver.openOutputStream(uri) ?: throw IOException("couldn't open $uri")
        out.use { write(context, it) }
    }

    /** A short header about the app and phone, then each log file, oldest first. */
    private fun write(context: Context, out: OutputStream) {
        val header = buildString {
            appendLine("RefConnect ${BuildConfig.VERSION_NAME} (${BuildConfig.VERSION_CODE})")
            appendLine("Android ${Build.VERSION.RELEASE} (API ${Build.VERSION.SDK_INT}), ${Build.MANUFACTURER} ${Build.MODEL}")
            appendLine("Saved ${SimpleDateFormat("yyyy-MM-dd HH:mm:ss Z", Locale.US).format(Date())}")
        }
        out.write(header.toByteArray())
        val files = dir(context).listFiles { f -> f.name.endsWith(".log") }.orEmpty().sortedBy { it.name }
        if (files.isEmpty()) out.write("\nNo log files.\n".toByteArray())
        for (f in files) {
            out.write("\n===== ${f.name} =====\n".toByteArray())
            f.inputStream().use { it.copyTo(out) }
        }
    }
}
