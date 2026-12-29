/* trust <certificate.pem>: trust one certificate for the current Wine user.
 * It ends up in the app's private Wine folder, never in the Mac keychain. */
#include <windows.h>
#include <wincrypt.h>
#include <stdio.h>

int wmain(int argc, WCHAR **argv)
{
    char pem[16384]; BYTE der[8192]; DWORD n = 0, size = sizeof(der); HANDLE f; HCERTSTORE store; BOOL ok;
    if (argc != 2) return 2;
    f = CreateFileW(argv[1], GENERIC_READ, FILE_SHARE_READ, NULL, OPEN_EXISTING, 0, NULL);
    if (f == INVALID_HANDLE_VALUE || !ReadFile(f, pem, sizeof(pem), &n, NULL)) goto fail;
    CloseHandle(f);
    if (!CryptStringToBinaryA(pem, n, CRYPT_STRING_BASE64HEADER, der, &size, NULL, NULL)) goto fail;
    if (!(store = CertOpenStore(CERT_STORE_PROV_SYSTEM_W, 0, 0, CERT_SYSTEM_STORE_CURRENT_USER, L"Root"))) goto fail;
    ok = CertAddEncodedCertificateToStore(store, X509_ASN_ENCODING, der, size, CERT_STORE_ADD_REPLACE_EXISTING, NULL);
    CertCloseStore(store, 0);
    if (!ok) goto fail;
    puts("trusted");
    return 0;
fail:
    printf("failed: %08lx\n", GetLastError());
    return 1;
}
