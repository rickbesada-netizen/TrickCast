package app.trickcast

import android.content.Intent
import android.graphics.Bitmap
import android.graphics.Color
import android.graphics.Paint
import android.graphics.PixelFormat
import android.media.ImageReader
import android.media.MediaMetadataRetriever
import android.util.Log
import androidx.test.platform.app.InstrumentationRegistry
import androidx.test.uiautomator.By
import androidx.test.uiautomator.UiDevice
import androidx.test.uiautomator.UiObject2
import androidx.test.uiautomator.Until
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.io.ByteArrayOutputStream
import java.io.DataInputStream
import java.io.File
import java.net.HttpURLConnection
import java.net.Socket
import java.net.URL
import java.util.regex.Pattern

/** Mirrors the emulator's screen for real, to a simulated AirPlay TV on the host (10.0.2.2:7000, PIN 1234). */
class MirrorTest {
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val phone = UiDevice.getInstance(instrumentation)
    private val context = instrumentation.targetContext

    @Before
    fun open() {
        phone.executeShellCommand("pm grant app.trickcast android.permission.RECORD_AUDIO")
        phone.executeShellCommand("pm grant app.trickcast android.permission.POST_NOTIFICATIONS")
        context.startActivity(context.packageManager.getLaunchIntentForPackage("app.trickcast")!!
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TASK))
        find("Screens nearby")
        picture("1-home")
    }

    /** One failure must not spoil the tests after it. */
    @After
    fun tidy() {
        phone.setOrientationNatural()
        Settings.load(context).copy(fill = false).save(context)
        CastService.stop(context)
        Thread.sleep(1500)
    }

    private fun picture(name: String) {
        phone.waitForIdle(2000)
        phone.executeShellCommand("mkdir -p /sdcard/shots") // outlives the app, which is uninstalled afterwards
        phone.executeShellCommand("screencap -p /sdcard/shots/$name.png")
    }

    private fun find(text: String, seconds: Int = 20): UiObject2 {
        val found = phone.wait(Until.findObject(By.text(Pattern.compile(text))), seconds * 1000L)
        if (found == null) picture("missing-${text.filter { it.isLetter() }}")
        assertNotNull("\"$text\" did not appear", found)
        return found
    }

    private fun allowSharing() {
        // Android 14 asks "one app or everything", and starts at one app.
        phone.wait(Until.findObject(By.text(Pattern.compile("(?i)(share )?(a single|one) app"))), 4000)?.let {
            picture("choice-${System.currentTimeMillis() % 100000}")
            it.click()
            find("(?i)(share )?entire screen").click()
        }
        find("(?i)(start|start now|share screen|share entire screen|next)").click()
    }

    @Test
    fun mirrorsToAnAirPlayTv() {
        find("Add by IP address").click()
        find("AirPlay").click()
        phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000).text = "10.0.2.2:7000"
        find("Continue").click()
        find("Mirror my screen")
        picture("2-device")
        find("Mirror my screen").click()
        allowSharing()
        find("Type the code on.*")
        picture("3-code")
        phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000).text = "1234"
        find("Connect").click()
        find("Your screen is on", 30)
        Thread.sleep(8000)
        picture("4-live")
        find("Fill the TV").click()
        Thread.sleep(3000)
        assertTrue("Fill the TV did not turn on", Live.state.value.filling)
        find("Fill the TV").click()
        Thread.sleep(1500)
        assertTrue("it stopped by itself", Live.state.value.phase == Phase.LIVE)
        assertTrue("no sound was sent: ${Live.state.value.note}", Live.state.value.sound)
        find("Stop").click()
        assertTrue(phone.wait(Until.gone(By.text("Your screen is on")), 8000))

        // Again and again, now without a code.
        repeat(6) { round ->
            context.startActivity(context.packageManager.getLaunchIntentForPackage("app.trickcast")!!.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            find("Add by IP address").click()
            find("AirPlay").click()
            phone.wait(Until.findObject(By.clazz("android.widget.EditText")), 5000).text = "10.0.2.2:7000"
            find("Continue").click()
            find("Mirror my screen").click()
            allowSharing()
            find("Your screen is on", 30)
            Thread.sleep(4000)
            assertTrue("no sound in round $round: ${Live.state.value.note}", Live.state.value.sound)
            find("Stop").click()
            assertTrue(phone.wait(Until.gone(By.text("Your screen is on")), 8000))
        }
    }

    @Test
    fun showsAnAddressForBrowsers() {
        find("Any web browser").click()
        allowSharing()
        find("Then type this code", 30)
        Thread.sleep(3000)
        picture("5-browser")
        Thread.sleep(5000) // a still screen, so nothing new is being drawn
        assertTrue("a browser joining a still screen got no picture", joinAsBrowser().isNotEmpty())
        find("Stop").click()
    }

    /** What a browser is sent, as a picture. The header and one frame together are a whole MP4 file. */
    private fun seenByBrowser(name: String): Bitmap {
        val folder = context.getExternalFilesDir(null)!!
        val film = File(folder, "$name.mp4").apply { writeBytes(joinAsBrowser()) }
        val frame = MediaMetadataRetriever().run { setDataSource(film.path); getFrameAtTime(0) }
        assertNotNull("the picture could not be read", frame)
        File(folder, "$name.png").outputStream().use { frame!!.compress(Bitmap.CompressFormat.PNG, 100, it) }
        phone.executeShellCommand("cp ${folder.path}/$name.png /sdcard/shots/$name.png")
        return frame!!
    }

    /** Reattaching the screen can send one black frame first, so it may take a second look; it must not stay black. */
    private fun seenLit(name: String, isRight: (Bitmap) -> Boolean = { true }): Bitmap {
        repeat(6) { attempt ->
            val frame = seenByBrowser(name)
            if (isRight(frame) && (!isBlack(frame.getPixel(frame.width / 2, frame.height / 2)) || !isBlack(frame.getPixel(frame.width / 2, frame.height / 5)))) {
                Log.i("TrickCast", "$name seen at look ${attempt + 1}")
                return frame
            }
            Log.i("TrickCast", "$name wrong at look ${attempt + 1}, turned ${phone.displayRotation}, ${phone.displayWidth} wide")
            if (attempt == 0) phone.executeShellCommand("screencap -p /sdcard/shots/6-phone-at-$name.png")
            Thread.sleep(700)
        }
        throw AssertionError("the TV's picture stays wrong: $name")
    }

    private fun isBlack(colour: Int) = Color.red(colour) < 24 && Color.green(colour) < 24 && Color.blue(colour) < 24

    @Test
    fun fillsTheTv() {
        Settings.load(context).copy(fill = false).save(context)
        find("Any web browser").click()
        allowSharing()
        find("Then type this code", 30)
        Thread.sleep(2000)
        val upright = seenLit("6-upright")
        phone.setOrientationLeft()
        Thread.sleep(3000)
        val whole = seenLit("6-whole")
        assertTrue("the whole phone should have black above it", isBlack(whole.getPixel(whole.width / 2, whole.height / 40)))
        repeat(4) { turn ->
            phone.setOrientationNatural()
            Thread.sleep(1500)
            phone.setOrientationLeft()
            Thread.sleep(3000)
            runCatching { seenLit("6-without-$turn") { frame -> !isBlack(frame.getPixel(frame.width - 20, frame.height / 3)) } }
                .onFailure { Log.i("TrickCast", "look: wrong without filling too, turn $turn") }
        }
        phone.setOrientationNatural()
        find("Fill the TV").click()
        Thread.sleep(2000)
        picture("6-switch")
        assertTrue("it did not turn on: ${Live.state.value}", Live.state.value.filling)
        val stillUpright = seenLit("6-upright-filled")
        // The first and last rows of the phone are still there: its top edge sits at the top of the picture.
        for (frame in listOf(upright, stillUpright)) assertTrue("an upright phone was cut", !isBlack(frame.getPixel(frame.width / 2, frame.height / 40)))
        // Turned again and again, then left still: the TV must end up with the whole picture, edge to edge.
        lateinit var filled: Bitmap
        repeat(6) { turn ->
            phone.setOrientationNatural()
            Thread.sleep(1500)
            phone.setOrientationLeft()
            Thread.sleep(3000)
            filled = seenLit("6-filled-$turn") { frame ->
                listOf(20, frame.width / 2, frame.width - 20).all { x -> listOf(frame.height / 40, frame.height / 3).all { y -> !isBlack(frame.getPixel(x, y)) } }
            }
        }
        assertEquals(whole.width, filled.width)
        for (y in listOf(40, 2)) assertTrue("black is left at 1/$y", !isBlack(filled.getPixel(filled.width / 2, filled.height / y)))
        assertEquals(Phase.LIVE, Live.state.value.phase)
        phone.setOrientationNatural()
        // Off, on and off again, quickly.
        repeat(3) { find("Fill the TV").click(); Thread.sleep(1200) }
        assertTrue("it did not turn off", !Live.state.value.filling)
        phone.setOrientationLeft()
        Thread.sleep(3000)
        val again = seenLit("6-whole-again")
        assertTrue("it is still trimmed", isBlack(again.getPixel(again.width / 2, again.height / 40)))
        phone.setOrientationNatural()
        assertEquals(Phase.LIVE, Live.state.value.phase)
        find("Stop").click()
    }

    /** Red sides and a green middle go in; only green may come out, to the very edge. */
    @Test
    fun trimsExactlyTheSides() {
        val out = ImageReader.newInstance(1920, 1080, PixelFormat.RGBA_8888, 3)
        val trimmer = SideTrimmer(out.surface, 2340, 1920, 1080)
        val canvas = trimmer.input.lockCanvas(null)
        canvas.drawColor(Color.RED)
        canvas.drawRect(210f, 0f, 2130f, 1080f, Paint().apply { color = Color.GREEN })
        canvas.drawRect(210f, 0f, 2130f, 100f, Paint().apply { color = Color.BLUE })
        trimmer.input.unlockCanvasAndPost(canvas)
        var image = out.acquireLatestImage()
        repeat(50) { if (image == null) { Thread.sleep(100); image = out.acquireLatestImage() } }
        val plane = image!!.planes[0]
        fun at(x: Int, y: Int) = List(3) { plane.buffer.get(y * plane.rowStride + x * plane.pixelStride + it).toInt() and 255 }
        for (x in listOf(1, 960, 1918)) {
            assertEquals("top at $x", listOf(0, 0, 255), at(x, 50))
            assertEquals("bottom at $x", listOf(0, 255, 0), at(x, 1000))
        }
        image!!.close()
        trimmer.release()
        out.close()
    }

    /** Watches for up to 8 seconds as a browser does; returns the header and the first frame. */
    private fun joinAsBrowser(): ByteArray {
        val state = Live.state.value
        val port = state.address.substringAfterLast(':').toInt()
        val ask = URL("http://127.0.0.1:$port/code").openConnection() as HttpURLConnection
        ask.doOutput = true
        ask.outputStream.use { it.write(state.browserCode.toByteArray()) }
        val token = ask.inputStream.bufferedReader().readText()
        Socket("127.0.0.1", port).use { socket ->
            socket.soTimeout = 8000
            socket.getOutputStream().write(("GET /live?t=$token HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
                "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n").toByteArray())
            val input = DataInputStream(socket.getInputStream().buffered())
            @Suppress("DEPRECATION")
            while (!input.readLine().isNullOrEmpty()) Unit
            val picture = ByteArrayOutputStream()
            // The format, then the header, then the first frame.
            repeat(3) {
                val text = input.readUnsignedByte() == 0x81
                val size = when (val n = input.readUnsignedByte()) { 126 -> input.readUnsignedShort(); 127 -> input.readLong().toInt(); else -> n }
                val part = ByteArray(size)
                input.readFully(part)
                if (!text) picture.write(part)
            }
            return picture.toByteArray()
        }
    }
}
