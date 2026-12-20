#ifndef BF_WIN_STUB_H
#define BF_WIN_STUB_H
#include <stddef.h>
#include <stdint.h>
#include <stdarg.h>
struct timespec { long tv_sec; long tv_nsec; };
typedef union { struct { unsigned int LowPart; int HighPart; } u; long long QuadPart; } LARGE_INTEGER;
typedef struct { unsigned int dwLowDateTime; unsigned int dwHighDateTime; } FILETIME;
typedef int BOOL;
typedef unsigned char BYTE;
typedef unsigned short WORD;
typedef unsigned int DWORD;
typedef int LONG;
typedef unsigned long ULONG;
typedef unsigned long long ULONGLONG;
typedef unsigned long long DWORD64;
typedef uintptr_t ULONG_PTR;
typedef intptr_t LONG_PTR;
typedef uintptr_t UINT_PTR;
typedef size_t SIZE_T;
typedef void *HANDLE, *HMODULE, *HINSTANCE, *LPVOID, *PVOID, *HLOCAL, *HGLOBAL, *HWND;
typedef const char *LPCSTR; typedef char *LPSTR; typedef const void *LPCVOID;
typedef const wchar_t *LPCWSTR; typedef wchar_t *LPWSTR;
typedef wchar_t WCHAR;
typedef int (*FARPROC)(void);
typedef struct { void *DebugInfo; LONG LockCount; LONG RecursionCount; HANDLE OwningThread; HANDLE LockSemaphore; ULONG_PTR SpinCount; } CRITICAL_SECTION;
typedef struct { WORD e_magic; WORD e_cblp; WORD e_cp; WORD e_crlc; WORD e_cparhdr; WORD e_minalloc; WORD e_maxalloc; WORD e_ss; WORD e_sp; WORD e_csum; WORD e_ip; WORD e_cs; WORD e_lfarlc; WORD e_ovno; WORD e_res[4]; WORD e_oemid; WORD e_oeminfo; WORD e_res2[10]; LONG e_lfanew; } IMAGE_DOS_HEADER;
typedef struct { WORD Machine; WORD NumberOfSections; DWORD TimeDateStamp; DWORD PointerToSymbolTable; DWORD NumberOfSymbols; WORD SizeOfOptionalHeader; WORD Characteristics; } IMAGE_FILE_HEADER;
typedef struct { DWORD VirtualAddress; DWORD Size; } IMAGE_DATA_DIRECTORY;
typedef struct { WORD Magic; BYTE MajorLinkerVersion; BYTE MinorLinkerVersion; DWORD SizeOfCode; DWORD SizeOfInitializedData; DWORD SizeOfUninitializedData; DWORD AddressOfEntryPoint; DWORD BaseOfCode; DWORD BaseOfData; ULONGLONG ImageBase; DWORD SectionAlignment; DWORD FileAlignment; WORD MajorOperatingSystemVersion; WORD MinorOperatingSystemVersion; WORD MajorImageVersion; WORD MinorImageVersion; WORD MajorSubsystemVersion; WORD MinorSubsystemVersion; DWORD Win32VersionValue; DWORD SizeOfImage; DWORD SizeOfHeaders; DWORD CheckSum; WORD Subsystem; WORD DllCharacteristics; ULONGLONG SizeOfStackReserve; ULONGLONG SizeOfStackCommit; ULONGLONG SizeOfHeapReserve; ULONGLONG SizeOfHeapCommit; DWORD LoaderFlags; DWORD NumberOfRvaAndSizes; IMAGE_DATA_DIRECTORY DataDirectory[16]; } IMAGE_OPTIONAL_HEADER;
typedef struct { DWORD Signature; IMAGE_FILE_HEADER FileHeader; IMAGE_OPTIONAL_HEADER OptionalHeader; } IMAGE_NT_HEADERS;
typedef struct { char Name[8]; union { DWORD PhysicalAddress; DWORD VirtualSize; } Misc; DWORD VirtualAddress; DWORD SizeOfRawData; DWORD PointerToRawData; DWORD PointerToRelocations; DWORD PointerToLinenumbers; WORD NumberOfRelocations; WORD NumberOfLinenumbers; DWORD Characteristics; } IMAGE_SECTION_HEADER;
typedef struct { DWORD OriginalFirstThunk; DWORD TimeDateStamp; DWORD ForwarderChain; DWORD Name; DWORD FirstThunk; } IMAGE_IMPORT_DESCRIPTOR;
typedef struct { WORD Hint; char Name[1]; } IMAGE_IMPORT_BY_NAME;
typedef struct { union { ULONGLONG AddressOfData; uintptr_t Function; } u1; } IMAGE_THUNK_DATA;
#define WINAPI
#define __stdcall
#define __fastcall
#define TRUE 1
#define FALSE 0
#ifndef NULL
#define NULL ((void*)0)
#endif
#define INVALID_HANDLE_VALUE ((HANDLE)(long)-1)
#define MAX_PATH 260
#define DLL_PROCESS_ATTACH 1
#define EXCEPTION_EXECUTE_HANDLER 1
#define FILE_APPEND_DATA 4
#define FILE_SHARE_READ 1
#define FILE_SHARE_WRITE 2
#define OPEN_ALWAYS 4
#define FILE_ATTRIBUTE_NORMAL 128
#define FILE_END 2
#define MEM_COMMIT 4096
#define MEM_RESERVE 8192
#define MEM_RELEASE 32768
#define PAGE_READWRITE 4
#define PAGE_EXECUTE_READWRITE 64
#define IMAGE_DOS_SIGNATURE 0x5A4D
#define IMAGE_NT_SIGNATURE 0x00004550
#define IMAGE_DIRECTORY_ENTRY_IMPORT 1
#define IMAGE_ORDINAL_FLAG64 0x8000000000000000ULL
typedef DWORD (*LPTHREAD_START_ROUTINE)(LPVOID);
HANDLE WINAPI GetProcessHeap(void);
LPVOID WINAPI HeapAlloc(HANDLE, DWORD, SIZE_T);
BOOL WINAPI HeapFree(HANDLE, DWORD, LPVOID);
HANDLE WINAPI GetCurrentProcess(void);
DWORD WINAPI GetCurrentProcessId(void);
ULONGLONG WINAPI GetTickCount64(void);
void WINAPI Sleep(DWORD);
BOOL WINAPI CloseHandle(HANDLE);
void WINAPI InitializeCriticalSection(CRITICAL_SECTION*);
void WINAPI DeleteCriticalSection(CRITICAL_SECTION*);
void WINAPI EnterCriticalSection(CRITICAL_SECTION*);
void WINAPI LeaveCriticalSection(CRITICAL_SECTION*);
HANDLE WINAPI CreateThread(LPVOID, SIZE_T, LPTHREAD_START_ROUTINE, LPVOID, DWORD, DWORD*);
HANDLE WINAPI CreateFileA(LPCSTR, DWORD, DWORD, LPVOID, DWORD, DWORD, HANDLE);
BOOL WINAPI ReadFile(HANDLE, LPVOID, DWORD, DWORD*, LPVOID);
BOOL WINAPI WriteFile(HANDLE, LPCVOID, DWORD, DWORD*, LPVOID);
DWORD WINAPI SetFilePointer(HANDLE, LONG, LONG*, DWORD);
HMODULE WINAPI GetModuleHandleA(LPCSTR);
HMODULE WINAPI GetModuleHandleW(LPCWSTR);
DWORD WINAPI GetModuleFileNameA(HMODULE, LPSTR, DWORD);
DWORD WINAPI GetModuleFileNameW(HMODULE, LPWSTR, DWORD);
FARPROC WINAPI GetProcAddress(HMODULE, LPCSTR);
HMODULE WINAPI LoadLibraryW(LPCWSTR);
DWORD WINAPI GetEnvironmentVariableA(LPCSTR, LPSTR, DWORD);
LPWSTR WINAPI GetCommandLineW(void);
BOOL WINAPI DisableThreadLibraryCalls(HMODULE);
BOOL WINAPI TerminateProcess(HANDLE, unsigned int);
LPVOID WINAPI VirtualAlloc(LPVOID, SIZE_T, DWORD, DWORD);
BOOL WINAPI VirtualFree(LPVOID, SIZE_T, DWORD);
BOOL WINAPI VirtualProtect(LPVOID, SIZE_T, DWORD, DWORD*);
int WINAPI wvsprintfA(LPSTR, LPCSTR, va_list);
LONG InterlockedCompareExchange(volatile LONG*, LONG, LONG);
LONG InterlockedExchange(volatile LONG*, LONG);
LONG InterlockedIncrement(volatile LONG*);
PVOID InterlockedExchangePointer(volatile PVOID*, PVOID);
PVOID InterlockedCompareExchangePointer(volatile PVOID*, PVOID, PVOID);
void MemoryBarrier(void);
typedef int MH_STATUS;
#define MH_OK 0
#define MH_ERROR_ALREADY_INITIALIZED 1
MH_STATUS MH_Initialize(void);
MH_STATUS MH_CreateHook(LPVOID, LPVOID, LPVOID*);
MH_STATUS MH_EnableHook(LPVOID);
MH_STATUS MH_DisableHook(LPVOID);
#define PIPE_ACCESS_DUPLEX 3
#define PIPE_TYPE_BYTE 0
#define PIPE_READMODE_BYTE 0
#define PIPE_WAIT 0
#define PIPE_UNLIMITED_INSTANCES 255
#define ERROR_PIPE_CONNECTED 535
#define CP_UTF8 65001
HANDLE WINAPI CreateNamedPipeA(LPCSTR, DWORD, DWORD, DWORD, DWORD, DWORD, DWORD, LPVOID);
BOOL WINAPI ConnectNamedPipe(HANDLE, LPVOID);
BOOL WINAPI DisconnectNamedPipe(HANDLE);
DWORD WINAPI GetLastError(void);
BOOL WINAPI FlushFileBuffers(HANDLE);
DWORD WINAPI GetEnvironmentVariableW(LPCWSTR, LPWSTR, DWORD);
int WINAPI WideCharToMultiByte(unsigned int, DWORD, LPCWSTR, int, LPSTR, int, LPCSTR, BOOL*);
void *memcpy(void *, const void *, size_t);
BOOL WINAPI CreateDirectoryA(LPCSTR, LPVOID);
typedef void *LPSECURITY_ATTRIBUTES;
typedef struct { DWORD nLength; LPVOID lpSecurityDescriptor; BOOL bInheritHandle; } SECURITY_ATTRIBUTES;
int rand(void);
void srand(unsigned int);
void *malloc(size_t);
void free(void *);
int nanosleep(const struct timespec *, struct timespec *);
BOOL WINAPI QueryPerformanceCounter(LARGE_INTEGER *);
BOOL WINAPI QueryPerformanceFrequency(LARGE_INTEGER *);
void WINAPI GetSystemTimeAsFileTime(FILETIME *);
DWORD WINAPI GetTickCount(void);
void WINAPI GetSystemTime(LPVOID);
int rand(void);
void srand(unsigned int);
void *malloc(size_t);
void free(void *);
int nanosleep(const struct timespec *, struct timespec *);
BOOL WINAPI QueryPerformanceCounter(LARGE_INTEGER *);
BOOL WINAPI QueryPerformanceFrequency(LARGE_INTEGER *);
void WINAPI GetSystemTimeAsFileTime(FILETIME *);
DWORD WINAPI GetTickCount(void);
void WINAPI GetSystemTime(LPVOID);
#endif
