"""Build the DOCX template for valuation_report_v1 (version 2).

Placeholders are documented in services/report/app/rendering/docx_renderer.py
(PLACEHOLDER_FIELDS); {{REPORT_BODY}} is replaced by generated report sections.
The template is a project shell: final methodology/legal review is still required
(status requires_review) and the report is marked as unsigned/requires review.
"""
from pathlib import Path
from docx import Document
from docx.enum.table import WD_TABLE_ALIGNMENT
from docx.enum.text import WD_ALIGN_PARAGRAPH
from docx.oxml import OxmlElement
from docx.oxml.ns import qn
from docx.shared import Mm, Pt, RGBColor

ROOT = Path(__file__).resolve().parent
OUT = ROOT / "valuation_report_v1_v2.docx"
OUT.parent.mkdir(parents=True, exist_ok=True)

FONT = "DejaVu Sans"
MUTED = RGBColor(0x55, 0x5B, 0x66)
NOTICE = RGBColor(0x8A, 0x1B, 0x00)
ACCENT = RGBColor(0x1F, 0x3A, 0x5F)

doc = Document()
# A4 + поля
sec = doc.sections[0]
sec.page_width = Mm(210); sec.page_height = Mm(297)
sec.left_margin = Mm(20); sec.right_margin = Mm(18)
sec.top_margin = Mm(18); sec.bottom_margin = Mm(18)

for style_name in ("Normal", "Title", "Subtitle", "Heading 1", "Heading 2", "Heading 3"):
    try:
        st = doc.styles[style_name]
    except KeyError:
        continue
    st.font.name = FONT
    rpr = st.element.get_or_add_rPr()
    rfonts = rpr.find(qn("w:rFonts"))
    if rfonts is None:
        rfonts = OxmlElement("w:rFonts"); rpr.insert(0, rfonts)
    for attr in ("w:ascii", "w:hAnsi", "w:cs", "w:eastAsia"):
        rfonts.set(qn(attr), FONT)
    if style_name == "Normal":
        st.font.size = Pt(10.5)
    if style_name in ("Title", "Subtitle"):
        st.font.color.rgb = ACCENT
    if style_name.startswith("Heading"):
        st.font.color.rgb = ACCENT

def p(text="", style=None, *, align=None, size=None, bold=None, color=None, space_after=None):
    para = doc.add_paragraph(style=style)
    if text:
        run = para.add_run(text)
        if size: run.font.size = Pt(size)
        if bold is not None: run.bold = bold
        if color: run.font.color.rgb = color
    if align is not None: para.alignment = align
    if space_after is not None: para.paragraph_format.space_after = Pt(space_after)
    return para

def kv_table(rows, widths=(58, 112)):
    table = doc.add_table(rows=0, cols=2)
    table.style = "Table Grid"
    table.alignment = WD_TABLE_ALIGNMENT.CENTER
    for label, value in rows:
        cells = table.add_row().cells
        cells[0].width = Mm(widths[0]); cells[1].width = Mm(widths[1])
        p0 = cells[0].paragraphs[0]; r0 = p0.add_run(label); r0.bold = True; r0.font.size = Pt(9.5)
        p1 = cells[1].paragraphs[0]; r1 = p1.add_run(value); r1.font.size = Pt(9.5)
    doc.add_paragraph()
    return table

# Header (placeholders are filled by renderer)
hdr = sec.header.paragraphs[0]
hr = hdr.add_run("{{project.title}} · Отчёт {{report.number}}")
hr.font.size = Pt(8.5); hr.font.color.rgb = MUTED
hdr.alignment = WD_ALIGN_PARAGRAPH.RIGHT

# ----------------------------- Title page -----------------------------
p("ОТЧЁТ ОБ ОЦЕНКЕ", size=26, bold=True, color=ACCENT, space_after=6)
p("{{project.title}}", style="Subtitle", size=14, color=MUTED, space_after=18)
p("Объект оценки: {{asset.kind}}", size=12, space_after=4)
p("Адрес: {{asset.address}}", size=12, space_after=18)

kv_table([
    ("Номер отчёта", "{{report.number}}"),
    ("Дата подготовки", "{{report.date}}"),
    ("Стадия", "{{stage_label}}"),
    ("Вид стоимости", "{{assignment.value_type}}"),
    ("Итоговая стоимость", "{{calculation.value}}"),
    ("Ответственный", "{{report.responsible}}"),
])
p("Проект шаблона отчёта. Требует проверки методики и оформления.", size=9, bold=True, color=NOTICE, space_after=4)
p("Шаблон: {{template.code}}, версия {{template.version}}. Документ не подписан электронной подписью.", size=8.5, color=MUTED)
doc.add_page_break()

# ----------------------------- Summary -----------------------------
doc.add_heading("Общие сведения", level=1)
kv_table([
    ("Заказчик", "{{assignment.customer}}"),
    ("Цель оценки", "{{assignment.purpose}}"),
    ("Вид стоимости", "{{assignment.value_type}}"),
    ("Дата оценки", "{{assignment.valuation_date}}"),
    ("Объект оценки", "{{asset.kind}}"),
    ("Адрес", "{{asset.address}}"),
    ("Кадастровый номер", "{{asset.cadastral_no}}"),
    ("Площадь, м²", "{{asset.area_m2}}"),
    ("Итоговая стоимость", "{{calculation.value}}"),
    ("Метод расчёта", "{{calculation.method_code}} (v{{calculation.method_version}})"),
    ("Ответственный", "{{report.responsible}}"),
    ("Номер и дата отчёта", "{{report.number}} от {{report.date}}"),
])

doc.add_heading("Методические основания и порядок подготовки", level=1)
p("Отчёт подготовлен по результатам оценки, выполненной в соответствии с заданием на оценку "
  "и применимыми требованиями законодательства Российской Федерации об оценочной деятельности. "
  "Подходы, методы, корректировки, источники, допущения и ограничения приведены в разделах отчёта ниже.")
p("Настоящий документ сформирован по шаблону {{template.code}} (версия {{template.version}}) на основании "
  "зафиксированного снимка оценки. Шаблон является проектом и подлежит методической проверке и утверждению "
  "уполномоченным лицом; до утверждения отчёт имеет статус «требует проверки методики и оформления». "
  "Электронная подпись не применялась.")

doc.add_heading("Состав отчёта", level=1)
p("Разделы отчёта, сформированные по зафиксированному снимку оценки, приведены ниже.")
# Marker: renderer inserts generated report body here and removes this paragraph.
p("{{REPORT_BODY}}")

# ----------------------------- Signatures -----------------------------
doc.add_heading("Подписи", level=1)
p("Ответственный исполнитель: {{report.responsible}}")
p("Подпись: ______________________________")
p("Дата: {{report.date}}")
p("Отчёт № {{report.number}} · версия {{report.version}} · стадия: {{stage_label}}", size=9, color=MUTED)
p("Документ сформирован автоматически и не подписан электронной подписью; требует проверки и подписания.", size=8.5, color=NOTICE)

doc.save(str(OUT))
print("saved", OUT, "bytes", OUT.stat().st_size)

