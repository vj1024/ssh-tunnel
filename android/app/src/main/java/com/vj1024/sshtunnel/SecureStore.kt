package com.vj1024.sshtunnel

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Log
import mobile.BlobStore
import java.io.File
import java.security.KeyStore
import javax.crypto.AEADBadTagException
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Stores the configuration encrypted with a key that never leaves the
 * Android Keystore, so a copied file is useless without this device.
 * Layout: one format byte, the 12 byte IV, then ciphertext and GCM tag.
 */
class SecureStore(context: Context) : BlobStore {
    private val file = File(context.noBackupFilesDir, "config.bin")
    private val lock = Any()

    /** True when a stored configuration could not be decrypted any more and
     *  was set aside, so that the engine started empty. */
    @Volatile
    var discarded: Boolean = false
        private set

    override fun load(): ByteArray = synchronized(lock) {
        // Nothing stored yet is not an error: the engine starts with defaults.
        if (!file.exists()) return ByteArray(0)
        val blob = file.readBytes()
        if (blob.size <= HEADER || blob[0] != FORMAT.toByte()) return setAside(null)
        // A wrong tag means the key behind this file is gone (the device was
        // reset, the Keystore entry was lost), so nothing can bring the data
        // back. Any other exception, such as the Keystore being unavailable
        // right after a reboot, may be temporary: it propagates instead and
        // the next init tries again.
        try {
            val cipher = Cipher.getInstance("AES/GCM/NoPadding")
            cipher.init(Cipher.DECRYPT_MODE, key(), GCMParameterSpec(TAG_BITS, blob, IV_OFFSET, IV_SIZE))
            cipher.doFinal(blob, HEADER, blob.size - HEADER)
        } catch (e: AEADBadTagException) {
            setAside(e)
        }
    }

    override fun save(blob: ByteArray) = synchronized(lock) {
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, key())
        val iv = cipher.iv
        val sealed = cipher.doFinal(blob)
        val out = ByteArray(HEADER + sealed.size)
        out[0] = FORMAT.toByte()
        iv.copyInto(out, IV_OFFSET)
        sealed.copyInto(out, HEADER)

        // Write-then-rename so a crash mid-write cannot leave a truncated file.
        val tmp = File(file.parentFile, "config.bin.tmp")
        tmp.writeBytes(out)
        if (!tmp.renameTo(file)) {
            file.delete()
            check(tmp.renameTo(file)) { "无法写入配置文件" }
        }
    }

    /** Moves an unreadable configuration out of the way, keeping a copy. */
    private fun setAside(cause: Exception?): ByteArray {
        Log.w(TAG, "the stored configuration cannot be read; starting empty", cause)
        discarded = true
        val copy = File(file.parentFile, "config.bin.unreadable")
        copy.delete()
        if (!file.renameTo(copy)) file.delete()
        return ByteArray(0)
    }

    private fun key(): SecretKey {
        val keyStore = KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
        (keyStore.getKey(KEY_ALIAS, null) as? SecretKey)?.let { return it }
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
        generator.init(
            KeyGenParameterSpec.Builder(
                KEY_ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .build(),
        )
        return generator.generateKey()
    }

    private companion object {
        const val TAG = "ssh-tunnel"
        const val ANDROID_KEYSTORE = "AndroidKeyStore"
        const val KEY_ALIAS = "ssh-tunnel-config"
        const val FORMAT = 1
        const val IV_SIZE = 12
        const val TAG_BITS = 128
        const val IV_OFFSET = 1
        const val HEADER = 1 + IV_SIZE
    }
}
