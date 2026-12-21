package jsenv

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"

	"github.com/dop251/goja"
)

func registerCryptoAPI(vm *goja.Runtime, javaObj *goja.Object, b *bridge) {
	_ = javaObj.Set("createSymmetricCrypto", func(call goja.FunctionCall) goja.Value {
		transformation := strings.TrimSpace(call.Argument(0).String())
		var key []byte
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Argument(1)) && !goja.IsNull(call.Argument(1)) {
			key = jsBytes(call.Argument(1))
		}
		var iv []byte
		if len(call.Arguments) > 2 && !goja.IsUndefined(call.Argument(2)) && !goja.IsNull(call.Argument(2)) {
			iv = jsBytes(call.Argument(2))
		}
		return b.symmetricCryptoObject(transformation, key, iv)
	})
	_ = javaObj.Set("aesDecodeToString", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricDecryptString(call.Argument(2).String(), []byte(call.Argument(1).String()), []byte(call.Argument(3).String()), call.Argument(0).String(), false)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("aesBase64DecodeToString", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricDecryptString(call.Argument(2).String(), []byte(call.Argument(1).String()), []byte(call.Argument(3).String()), call.Argument(0).String(), false)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("aesEncodeToBase64String", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricEncryptString(call.Argument(2).String(), []byte(call.Argument(1).String()), []byte(call.Argument(3).String()), call.Argument(0).String(), true)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("aesEncodeToString", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricEncryptString(call.Argument(2).String(), []byte(call.Argument(1).String()), []byte(call.Argument(3).String()), call.Argument(0).String(), true)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("aesEncodeArgsBase64Str", func(call goja.FunctionCall) goja.Value {
		key, _ := base64.StdEncoding.DecodeString(call.Argument(1).String())
		iv := []byte(call.Argument(4).String())
		transformation := fmt.Sprintf("AES/%s/%s", call.Argument(2).String(), call.Argument(3).String())
		out, err := symmetricEncryptString(transformation, key, iv, call.Argument(0).String(), true)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("aesDecodeArgsBase64Str", func(call goja.FunctionCall) goja.Value {
		key, _ := base64.StdEncoding.DecodeString(call.Argument(1).String())
		iv, _ := base64.StdEncoding.DecodeString(call.Argument(4).String())
		transformation := fmt.Sprintf("AES/%s/%s", call.Argument(2).String(), call.Argument(3).String())
		out, err := symmetricDecryptString(transformation, key, iv, call.Argument(0).String(), false)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("digestHex", func(call goja.FunctionCall) goja.Value {
		sum, err := digestBytes(call.Argument(0).String(), call.Argument(1).String())
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(hex.EncodeToString(sum))
	})
	_ = javaObj.Set("digestBase64Str", func(call goja.FunctionCall) goja.Value {
		sum, err := digestBytes(call.Argument(0).String(), call.Argument(1).String())
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(base64.StdEncoding.EncodeToString(sum))
	})
	_ = javaObj.Set("HMacHex", func(call goja.FunctionCall) goja.Value {
		sum, err := hmacBytes(call.Argument(0).String(), call.Argument(1).String(), call.Argument(2).String())
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(hex.EncodeToString(sum))
	})
	_ = javaObj.Set("HMacBase64", func(call goja.FunctionCall) goja.Value {
		sum, err := hmacBytes(call.Argument(0).String(), call.Argument(1).String(), call.Argument(2).String())
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(base64.StdEncoding.EncodeToString(sum))
	})
	_ = javaObj.Set("desDecodeToString", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricDecryptString(call.Argument(2).String(), []byte(call.Argument(1).String()), []byte(call.Argument(3).String()), call.Argument(0).String(), false)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("desEncodeToBase64String", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricEncryptString(call.Argument(2).String(), []byte(call.Argument(1).String()), []byte(call.Argument(3).String()), call.Argument(0).String(), true)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("tripleDESDecodeStr", func(call goja.FunctionCall) goja.Value {
		transformation := fmt.Sprintf("DESede/%s/%s", call.Argument(2).String(), call.Argument(3).String())
		out, err := symmetricDecryptString(transformation, []byte(call.Argument(1).String()), []byte(call.Argument(4).String()), call.Argument(0).String(), false)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
	_ = javaObj.Set("tripleDESEncodeBase64Str", func(call goja.FunctionCall) goja.Value {
		transformation := fmt.Sprintf("DESede/%s/%s", call.Argument(2).String(), call.Argument(3).String())
		out, err := symmetricEncryptString(transformation, []byte(call.Argument(1).String()), []byte(call.Argument(4).String()), call.Argument(0).String(), true)
		if err != nil {
			return goja.Undefined()
		}
		return vm.ToValue(out)
	})
}

func jsBytes(value goja.Value) []byte {
	if value == nil || goja.IsUndefined(value) || goja.IsNull(value) {
		return nil
	}
	exported := value.Export()
	switch v := exported.(type) {
	case []byte:
		return v
	case string:
		return []byte(v)
	case []any:
		out := make([]byte, 0, len(v))
		for _, item := range v {
			switch n := item.(type) {
			case float64:
				out = append(out, byte(int64(n)))
			case int:
				out = append(out, byte(n))
			case int64:
				out = append(out, byte(n))
			}
		}
		return out
	default:
		return []byte(value.String())
	}
}

func (b *bridge) symmetricCryptoObject(transformation string, key, iv []byte) goja.Value {
	obj := b.vm.NewObject()
	_ = obj.Set("encrypt", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricCryptBytes(transformation, key, iv, []byte(call.Argument(0).String()), true)
		if err != nil {
			return goja.Undefined()
		}
		return b.vm.ToValue(out)
	})
	_ = obj.Set("decrypt", func(call goja.FunctionCall) goja.Value {
		input := decodeCryptoInput(call.Argument(0).String())
		out, err := symmetricCryptBytes(transformation, key, iv, input, false)
		if err != nil {
			return goja.Undefined()
		}
		return b.vm.ToValue(out)
	})
	_ = obj.Set("encryptBase64", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricEncryptBytesRaw(transformation, key, iv, []byte(call.Argument(0).String()))
		if err != nil {
			return goja.Undefined()
		}
		return b.vm.ToValue(base64.StdEncoding.EncodeToString(out))
	})
	_ = obj.Set("encryptHex", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricEncryptBytesRaw(transformation, key, iv, []byte(call.Argument(0).String()))
		if err != nil {
			return goja.Undefined()
		}
		return b.vm.ToValue(hex.EncodeToString(out))
	})
	_ = obj.Set("decryptStr", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricDecryptStrRaw(transformation, key, iv, call.Argument(0).String())
		if err != nil {
			return goja.Undefined()
		}
		return b.vm.ToValue(out)
	})
	_ = obj.Set("decryptHex", func(call goja.FunctionCall) goja.Value {
		out, err := symmetricCryptBytes(transformation, key, iv, decodeCryptoInput(call.Argument(0).String()), false)
		if err != nil {
			return goja.Undefined()
		}
		return b.vm.ToValue(hex.EncodeToString(out))
	})
	return obj
}

func digestBytes(data, algorithm string) ([]byte, error) {
	var h hash.Hash
	switch strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(algorithm), "-", "")) {
	case "MD5":
		h = md5.New()
	case "SHA1", "SHA":
		h = sha1.New()
	case "SHA256":
		h = sha256.New()
	case "SHA384":
		h = sha512.New384()
	case "SHA512":
		h = sha512.New()
	default:
		return nil, fmt.Errorf("unsupported digest %s", algorithm)
	}
	h.Write([]byte(data))
	return h.Sum(nil), nil
}

func hmacBytes(data, key, algorithm string) ([]byte, error) {
	var newHash func() hash.Hash
	switch strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(algorithm), "-", "")) {
	case "MD5":
		newHash = md5.New
	case "SHA1", "SHA":
		newHash = sha1.New
	case "SHA256":
		newHash = sha256.New
	case "SHA384":
		newHash = sha512.New384
	case "SHA512":
		newHash = sha512.New
	default:
		return nil, fmt.Errorf("unsupported hmac %s", algorithm)
	}
	mac := hmac.New(newHash, []byte(key))
	mac.Write([]byte(data))
	return mac.Sum(nil), nil
}

func symmetricEncryptString(transformation string, key, iv []byte, data string, base64Output bool) (string, error) {
	out, err := symmetricEncryptBytesRaw(transformation, key, iv, []byte(data))
	if err != nil {
		return "", err
	}
	if base64Output {
		return base64.StdEncoding.EncodeToString(out), nil
	}
	return string(out), nil
}

func symmetricDecryptString(transformation string, key, iv []byte, data string, _ bool) (string, error) {
	return symmetricDecryptStrRaw(transformation, key, iv, data)
}

func symmetricDecryptStrRaw(transformation string, key, iv []byte, data string) (string, error) {
	out, err := symmetricCryptBytes(transformation, key, iv, decodeCryptoInput(data), false)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func decodeCryptoInput(data string) []byte {
	trimmed := strings.TrimSpace(data)
	if len(trimmed) > 0 && len(trimmed)%2 == 0 && isHexText(trimmed) {
		if decoded, err := hex.DecodeString(trimmed); err == nil {
			return decoded
		}
	}
	if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		return decoded
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(trimmed); err == nil {
		return decoded
	}
	return []byte(data)
}

func isHexText(text string) bool {
	for _, ch := range text {
		if (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F') {
			continue
		}
		return false
	}
	return true
}

func symmetricEncryptBytesRaw(transformation string, key, iv, data []byte) ([]byte, error) {
	return symmetricCryptBytes(transformation, key, iv, data, true)
}

func symmetricCryptBytes(transformation string, key, iv, data []byte, encrypt bool) ([]byte, error) {
	parts := strings.Split(strings.TrimSpace(transformation), "/")
	algorithm := strings.ToUpper(strings.TrimSpace(parts[0]))
	mode := "ECB"
	padding := "PKCS5PADDING"
	if len(parts) > 1 && strings.TrimSpace(parts[1]) != "" {
		mode = strings.ToUpper(strings.TrimSpace(parts[1]))
	}
	if len(parts) > 2 && strings.TrimSpace(parts[2]) != "" {
		padding = strings.ToUpper(strings.TrimSpace(parts[2]))
	}
	var newBlock func([]byte) (cipher.Block, error)
	switch algorithm {
	case "AES":
		newBlock = aes.NewCipher
	case "DES":
		newBlock = des.NewCipher
	case "DESEDE", "TRIPLEDES", "3DES":
		newBlock = des.NewTripleDESCipher
	default:
		return nil, fmt.Errorf("unsupported symmetric algorithm %s", algorithm)
	}
	block, err := newBlock(key)
	if err != nil {
		return nil, err
	}
	if mode == "GCM" {
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		if len(iv) == 0 {
			iv = make([]byte, gcm.NonceSize())
			if encrypt {
				_, _ = rand.Read(iv)
			}
		}
		if encrypt {
			nonce := iv
			if len(nonce) > gcm.NonceSize() {
				nonce = nonce[:gcm.NonceSize()]
			}
			return gcm.Seal(nil, nonce, data, nil), nil
		}
		if len(iv) != gcm.NonceSize() && len(iv) != gcm.NonceSize()+len(data) {
			// In decrypt mode the nonce may be prefixed to ciphertext when iv is empty.
			if len(iv) == 0 && len(data) >= gcm.NonceSize() {
				return gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
			}
		}
		nonce := iv
		if len(nonce) > gcm.NonceSize() {
			nonce = nonce[:gcm.NonceSize()]
		}
		return gcm.Open(nil, nonce, data, nil)
	}
	if encrypt {
		data = applyPadding(data, block.BlockSize(), padding)
	} else if padding != "NOPADDING" {
		defer func() {}()
	}
	blockSize := block.BlockSize()
	if len(data) == 0 || len(data)%blockSize != 0 {
		if !encrypt && padding != "NOPADDING" {
			return nil, fmt.Errorf("ciphertext length %d is not a multiple of block size %d", len(data), blockSize)
		}
	}
	var out []byte
	switch mode {
	case "ECB":
		out = make([]byte, len(data))
		buf := make([]byte, blockSize)
		for offset := 0; offset < len(data); offset += blockSize {
			if encrypt {
				block.Encrypt(buf, data[offset:offset+blockSize])
			} else {
				block.Decrypt(buf, data[offset:offset+blockSize])
			}
			copy(out[offset:offset+blockSize], buf)
		}
	case "CBC", "CFB", "OFB", "CTR":
		if len(iv) != blockSize {
			return nil, fmt.Errorf("%s requires %d-byte iv, got %d", mode, blockSize, len(iv))
		}
		out = make([]byte, len(data))
		switch mode {
		case "CBC":
			if encrypt {
				cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, data)
			} else {
				cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
			}
		case "CFB":
			if encrypt {
				cipher.NewCFBEncrypter(block, iv).XORKeyStream(out, data)
			} else {
				cipher.NewCFBDecrypter(block, iv).XORKeyStream(out, data)
			}
		case "OFB":
			cipher.NewOFB(block, iv).XORKeyStream(out, data)
		case "CTR":
			cipher.NewCTR(block, iv).XORKeyStream(out, data)
		}
	default:
		return nil, fmt.Errorf("unsupported cipher mode %s", mode)
	}
	if !encrypt && padding != "NOPADDING" {
		return removePadding(out, blockSize)
	}
	return out, nil
}

func applyPadding(data []byte, blockSize int, padding string) []byte {
	switch padding {
	case "NOPADDING":
		if len(data)%blockSize != 0 {
			data = append(data, make([]byte, blockSize-len(data)%blockSize)...)
		}
		return data
	case "ZEROPADDING":
		if rem := len(data) % blockSize; rem != 0 {
			data = append(data, make([]byte, blockSize-rem)...)
		}
		return data
	default: // PKCS5Padding / PKCS7Padding
		padLen := blockSize - len(data)%blockSize
		return append(data, bytes.Repeat([]byte{byte(padLen)}, padLen)...)
	}
}

func removePadding(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	padLen := int(data[len(data)-1])
	if padLen <= 0 || padLen > blockSize || padLen > len(data) {
		// Be permissive for servers using zero padding.
		return bytes.TrimRight(data, "\x00"), nil
	}
	for _, b := range data[len(data)-padLen:] {
		if int(b) != padLen {
			return bytes.TrimRight(data, "\x00"), nil
		}
	}
	return data[:len(data)-padLen], nil
}
