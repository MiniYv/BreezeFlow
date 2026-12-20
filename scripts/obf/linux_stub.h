#ifndef BF_LINUX_STUB_H
#define BF_LINUX_STUB_H
#include <stddef.h>
#include <stdint.h>
#include <stdarg.h>
typedef long ssize_t;
typedef long time_t;
typedef int pid_t;
typedef unsigned int useconds_t;
typedef unsigned long pthread_t;
typedef int napi_status;
struct timespec { time_t tv_sec; long tv_nsec; };
struct link_map { long l_addr; char *l_name; void *l_ld; };
typedef uint64_t Elf64_Addr; typedef uint64_t Elf64_Xword; typedef int64_t Elf64_Sxword; typedef uint32_t Elf64_Word; typedef uint16_t Elf64_Half;
typedef struct { Elf64_Word st_name; unsigned char st_info; unsigned char st_other; Elf64_Half st_shndx; Elf64_Addr st_value; Elf64_Xword st_size; } Elf64_Sym;
typedef struct { Elf64_Addr r_offset; Elf64_Xword r_info; Elf64_Sxword r_addend; } Elf64_Rela;
typedef struct { Elf64_Sxword d_tag; union { Elf64_Xword d_val; Elf64_Addr d_ptr; } d_un; } Elf64_Dyn;
typedef struct { Elf64_Addr d_ptr; } __dummy_elf;
#define ElfW(type) Elf64_##type
#define DT_NULL 0
#define DT_SYMTAB 6
#define DT_STRTAB 5
#define DT_SYMENT 11
#define DT_JMPREL 23
#define DT_PLTRELSZ 2
#define DT_PLTREL 20
#define DT_RELA 7
#define ELF64_R_SYM(i) ((uint32_t)((uint64_t)(i) >> 32))
#define ELF64_R_TYPE(i) ((uint32_t)(i))
#define R_X86_64_JUMP_SLOT 7
#define R_X86_64_GLOB_DAT 6
#define R_AARCH64_JUMP_SLOT 1026
#define R_AARCH64_GLOB_DAT 1025
#define RTLD_DEFAULT ((void *)0)
#define RTLD_NEXT ((void *)-1)
#define RTLD_NOW 2
#define RTLD_NOLOAD 4
#define RTLD_GLOBAL 256
#define RTLD_DI_LINKMAP 2
#define PROT_READ 1
#define PROT_WRITE 2
#define O_RDONLY 0
#define O_WRONLY 1
#define O_CREAT 64
#define O_APPEND 1024
#define CLOCK_MONOTONIC 1
typedef struct { const char *dli_fname; void *dli_fbase; const char *dli_sname; void *dli_saddr; } Dl_info;
struct dl_phdr_info { Elf64_Addr dlpi_addr; const char *dlpi_name; const void *dlpi_phdr; int dlpi_phnum; };
int open(const char *, int, ...);
ssize_t read(int, void *, size_t);
ssize_t write(int, const void *, size_t);
int close(int);
char *getenv(const char *);
int snprintf(char *, size_t, const char *, ...);
int vsnprintf(char *, size_t, const char *, va_list);
char *strstr(const char *, const char *);
size_t strlen(const char *);
int strcmp(const char *, const char *);
char *strrchr(const char *, int);
void *calloc(size_t, size_t);
void *malloc(size_t);
void free(void *);
void *memcpy(void *, const void *, size_t);
void *memset(void *, int, size_t);
int mprotect(void *, size_t, int);
int getpagesize(void);
int clock_gettime(int, struct timespec *);
int usleep(useconds_t);
int pthread_create(pthread_t *, const void *, void *(*)(void *), void *);
int pthread_detach(pthread_t);
void *dlopen(const char *, int);
void *dlsym(void *, const char *);
int dlinfo(void *, int, void *);
int dladdr(const void *, Dl_info *);
int dl_iterate_phdr(int (*)(struct dl_phdr_info *, size_t, void *), void *);
char *dlerror(void);
pid_t getpid(void);
ssize_t readlink(const char *, char *, size_t);
long atol(const char *);
int getppid(void);
int rand(void);
void srand(unsigned int);
int nanosleep(const struct timespec *, struct timespec *);
int gettimeofday(struct timeval *, void *);
#endif
