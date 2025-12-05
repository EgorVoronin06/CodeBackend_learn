package main

import (
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Config содержит конфигурацию ротатора
type Config struct {
	Directory  string
	DaysOld    int
	Recursive  bool
	Compress   bool
	Pattern    string
	DryRun     bool
	Verbose    bool
	AutoYes    bool
	DeleteOld  bool
	MaxAgeDays int
}

// Stats содержит статистику выполнения
type Stats struct {
	TotalFiles int
	Processed  int
	Compressed int
	Renamed    int
	Deleted    int
	Errors     int
	Skipped    int
}

// LogRotator структура для ротатора логов
type LogRotator struct {
	config Config
	logger *log.Logger
	stats  Stats
}

// NewLogRotator создает новый экземпляр ротатора
func NewLogRotator(config Config) *LogRotator {
	return &LogRotator{
		config: config,
		logger: log.New(os.Stdout, "", log.LstdFlags),
		stats:  Stats{},
	}
}

// Run запускает процесс ротации
func (lr *LogRotator) Run() error {
	lr.logger.Printf("Запуск ротатора логов в директории: %s", lr.config.Directory)
	lr.logger.Printf("Параметры: дней=%d, рекурсивно=%v, сжатие=%v, шаблон=%s",
		lr.config.DaysOld, lr.config.Recursive, lr.config.Compress, lr.config.Pattern)

	if lr.config.DryRun {
		lr.logger.Println("РЕЖИМ ТЕСТИРОВАНИЯ: изменения не будут применены")
	}

	// Находим файлы для обработки
	files, err := lr.findLogFiles()
	if err != nil {
		return fmt.Errorf("ошибка поиска файлов: %v", err)
	}

	if len(files) == 0 {
		lr.logger.Println("Не найдено файлов для обработки")
		return nil
	}

	lr.stats.TotalFiles = len(files)
	lr.logger.Printf("Найдено %d файлов для обработки", len(files))

	// Запрашиваем подтверждение
	if !lr.config.AutoYes && !lr.config.DryRun && len(files) > 0 {
		if !lr.askForConfirmation(fmt.Sprintf("Продолжить обработку %d файлов?", len(files))) {
			lr.logger.Println("Операция отменена пользователем")
			return nil
		}
	}

	// Обрабатываем каждый файл
	for _, file := range files {
		if err := lr.processFile(file); err != nil {
			lr.logger.Printf("Ошибка обработки файла %s: %v", file, err)
			lr.stats.Errors++
		}
	}

	// Выводим статистику
	lr.printStats()

	return nil
}

// findLogFiles ищет файлы логов по заданным критериям
func (lr *LogRotator) findLogFiles() ([]string, error) {
	var files []string
	cutoffDate := time.Now().AddDate(0, 0, -lr.config.DaysOld)

	walkFunc := func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Пропускаем директории
		if info.IsDir() {
			if path != lr.config.Directory && !lr.config.Recursive {
				return filepath.SkipDir
			}
			return nil
		}

		// Проверяем соответствие шаблону
		if !lr.matchesPattern(path) {
			return nil
		}

		// Проверяем возраст файла
		if info.ModTime().After(cutoffDate) {
			if lr.config.Verbose {
				lr.logger.Printf("Пропускаем новый файл: %s (модифицирован: %v)",
					path, info.ModTime().Format("2006-01-02"))
			}
			lr.stats.Skipped++
			return nil
		}

		files = append(files, path)
		return nil
	}

	err := filepath.Walk(lr.config.Directory, walkFunc)
	return files, err
}

// matchesPattern проверяет соответствие файла шаблону
func (lr *LogRotator) matchesPattern(path string) bool {
	if lr.config.Pattern == "*" {
		return true
	}

	// Используем filepath.Match для паттернов
	matched, _ := filepath.Match(lr.config.Pattern, filepath.Base(path))
	if matched {
		return true
	}

	// Для Windows пути без учета регистра
	if strings.Contains(strings.ToLower(filepath.Base(path)), strings.ToLower(lr.config.Pattern)) {
		return true
	}

	return false
}

// processFile обрабатывает один файл лога
func (lr *LogRotator) processFile(filePath string) error {
	info, err := os.Stat(filePath)
	if err != nil {
		return err
	}

	// Проверяем, не является ли файл уже архивом
	if lr.isAlreadyArchived(filePath) {
		if lr.config.Verbose {
			lr.logger.Printf("Файл уже архивирован: %s", filePath)
		}
		lr.stats.Skipped++

		// Если нужно удалить старые архивы
		if lr.config.DeleteOld && lr.config.MaxAgeDays > 0 {
			maxAgeDate := time.Now().AddDate(0, 0, -lr.config.MaxAgeDays)
			if info.ModTime().Before(maxAgeDate) {
				return lr.deleteFile(filePath, info)
			}
		}
		return nil
	}

	if lr.config.Verbose {
		lr.logger.Printf("Обработка файла: %s (размер: %d KB, изменен: %v)",
			filePath, info.Size()/1024, info.ModTime().Format("2006-01-02 15:04:05"))
	}

	// Выполняем действие в зависимости от конфигурации
	if lr.config.Compress {
		return lr.compressFile(filePath, info)
	}

	return lr.renameFile(filePath, info)
}

// isAlreadyArchived проверяет, является ли файл архивом
func (lr *LogRotator) isAlreadyArchived(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".gz" || ext == ".zip" || ext == ".bz2" || strings.Contains(path, ".tar.")
}

// renameFile переименовывает файл, добавляя дату
func (lr *LogRotator) renameFile(filePath string, info os.FileInfo) error {
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)

	// Формируем новое имя с датой модификации
	dateStr := info.ModTime().Format("2006-01-02")
	newName := fmt.Sprintf("%s_%s%s", name, dateStr, ext)
	newPath := filepath.Join(dir, newName)

	// Проверяем, не существует ли уже файл с таким именем
	if _, err := os.Stat(newPath); err == nil {
		// Добавляем временную метку, чтобы избежать конфликта
		timestamp := time.Now().Format("150405")
		newName = fmt.Sprintf("%s_%s_%s%s", name, dateStr, timestamp, ext)
		newPath = filepath.Join(dir, newName)
	}

	if lr.config.DryRun {
		lr.logger.Printf("[DRY RUN] Переименование: %s -> %s", base, newName)
		lr.stats.Renamed++
		return nil
	}

	// Переименовываем файл
	if err := os.Rename(filePath, newPath); err != nil {
		return fmt.Errorf("ошибка переименования: %v", err)
	}

	lr.logger.Printf("Переименован: %s -> %s", base, newName)
	lr.stats.Renamed++
	return nil
}

// compressFile сжимает файл с помощью gzip
func (lr *LogRotator) compressFile(filePath string, info os.FileInfo) error {
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)
	ext := filepath.Ext(base)
	name := strings.TrimSuffix(base, ext)

	// Формируем имя для сжатого файла
	dateStr := info.ModTime().Format("2006-01-02")
	compressedName := fmt.Sprintf("%s_%s%s.gz", name, dateStr, ext)
	compressedPath := filepath.Join(dir, compressedName)

	if lr.config.DryRun {
		lr.logger.Printf("[DRY RUN] Сжатие: %s -> %s", base, compressedName)
		lr.stats.Compressed++
		return nil
	}

	// Открываем исходный файл
	srcFile, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("ошибка открытия файла: %v", err)
	}
	defer srcFile.Close()

	// Создаем сжатый файл
	dstFile, err := os.Create(compressedPath)
	if err != nil {
		return fmt.Errorf("ошибка создания файла: %v", err)
	}
	defer dstFile.Close()

	// Создаем writer для gzip
	gzWriter := gzip.NewWriter(dstFile)
	gzWriter.Name = base
	gzWriter.ModTime = info.ModTime()

	// Копируем данные
	if _, err := io.Copy(gzWriter, srcFile); err != nil {
		gzWriter.Close()
		return fmt.Errorf("ошибка сжатия: %v", err)
	}

	if err := gzWriter.Close(); err != nil {
		return fmt.Errorf("ошибка закрытия gzip writer: %v", err)
	}

	// Удаляем исходный файл
	if err := os.Remove(filePath); err != nil {
		lr.logger.Printf("Предупреждение: не удалось удалить исходный файл %s: %v", filePath, err)
	}

	lr.logger.Printf("Сжат: %s -> %s", base, compressedName)
	lr.stats.Compressed++
	return nil
}

// deleteFile удаляет файл
func (lr *LogRotator) deleteFile(filePath string, info os.FileInfo) error {
	if lr.config.DryRun {
		lr.logger.Printf("[DRY RUN] Удаление: %s (возраст: %v дней)",
			filepath.Base(filePath), time.Since(info.ModTime()).Hours()/24)
		lr.stats.Deleted++
		return nil
	}

	if err := os.Remove(filePath); err != nil {
		return fmt.Errorf("ошибка удаления: %v", err)
	}

	lr.logger.Printf("Удален: %s (возраст: %.0f дней)",
		filepath.Base(filePath), time.Since(info.ModTime()).Hours()/24)
	lr.stats.Deleted++
	return nil
}

// askForConfirmation запрашивает подтверждение у пользователя
func (lr *LogRotator) askForConfirmation(question string) bool {
	fmt.Printf("%s (y/N): ", question)

	var response string
	fmt.Scanln(&response)

	response = strings.ToLower(strings.TrimSpace(response))
	return response == "y" || response == "yes" || response == "д" || response == "да"
}

// printStats выводит статистику выполнения
func (lr *LogRotator) printStats() {
	lr.logger.Println("\n" + strings.Repeat("=", 50))
	lr.logger.Println("ИТОГИ:")
	lr.logger.Printf("  Всего найдено файлов: %d", lr.stats.TotalFiles)
	lr.logger.Printf("  Переименовано: %d", lr.stats.Renamed)
	lr.logger.Printf("  Сжато: %d", lr.stats.Compressed)
	lr.logger.Printf("  Удалено: %d", lr.stats.Deleted)
	lr.logger.Printf("  Пропущено: %d", lr.stats.Skipped)
	lr.logger.Printf("  Ошибок: %d", lr.stats.Errors)

	processed := lr.stats.Renamed + lr.stats.Compressed + lr.stats.Deleted
	lr.logger.Printf("  Успешно обработано: %d", processed)

	if lr.config.DryRun {
		lr.logger.Println("\nПримечание: запуск в тестовом режиме, изменения не применены")
	}
}

// parseFlags парсит аргументы командной строки
func parseFlags() Config {
	var config Config

	flag.StringVar(&config.Directory, "dir", ".", "Директория с файлами логов")
	flag.StringVar(&config.Directory, "d", ".", "Директория с файлами логов (сокращенный)")

	flag.IntVar(&config.DaysOld, "days", 7, "Количество дней для ротации")
	flag.IntVar(&config.DaysOld, "n", 7, "Количество дней для ротации (сокращенный)")

	flag.BoolVar(&config.Recursive, "recursive", false, "Рекурсивный поиск файлов")
	flag.BoolVar(&config.Recursive, "r", false, "Рекурсивный поиск файлов (сокращенный)")

	flag.BoolVar(&config.Compress, "compress", false, "Сжимать старые файлы")
	flag.BoolVar(&config.Compress, "c", false, "Сжимать старые файлы (сокращенный)")

	flag.StringVar(&config.Pattern, "pattern", "*.log", "Шаблон поиска файлов")
	flag.StringVar(&config.Pattern, "p", "*.log", "Шаблон поиска файлов (сокращенный)")

	flag.BoolVar(&config.DryRun, "dry-run", false, "Тестовый режим без изменений")
	flag.BoolVar(&config.Verbose, "verbose", false, "Подробный вывод")
	flag.BoolVar(&config.Verbose, "v", false, "Подробный вывод (сокращенный)")

	flag.BoolVar(&config.AutoYes, "yes", false, "Автоматическое подтверждение")
	flag.BoolVar(&config.AutoYes, "y", false, "Автоматическое подтверждение (сокращенный)")

	flag.BoolVar(&config.DeleteOld, "delete-old", false, "Удалять архивы старше max-age")
	flag.IntVar(&config.MaxAgeDays, "max-age", 365, "Максимальный возраст файлов для удаления (дней)")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Ротатор логов - переименовывает файлы логов старше указанного количества дней\n\n")
		fmt.Fprintf(os.Stderr, "Использование: %s [опции]\n\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "Опции:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nПримеры:\n")
		fmt.Fprintf(os.Stderr, "  %s -dir C:\\Logs -days 7 -compress -verbose\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  %s -d .\\logs -n 30 -r -y\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  %s -dir C:\\Logs -p \"*.txt\" --dry-run\n", os.Args[0])
		fmt.Fprintf(os.Stderr, "  %s -dir C:\\Logs --delete-old --max-age 90\n", os.Args[0])
	}

	flag.Parse()

	return config
}

func main() {
	config := parseFlags()

	// Проверяем обязательные параметры
	if config.Directory == "" {
		fmt.Fprintf(os.Stderr, "Ошибка: необходимо указать директорию\n")
		flag.Usage()
		os.Exit(1)
	}

	// Проверяем существование директории
	if _, err := os.Stat(config.Directory); os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Ошибка: директория %s не существует\n", config.Directory)
		os.Exit(1)
	}

	// Создаем и запускаем ротатор
	rotator := NewLogRotator(config)

	if err := rotator.Run(); err != nil {
		log.Fatalf("Ошибка: %v", err)
	}
}
